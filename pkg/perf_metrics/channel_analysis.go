package perfmetrics

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/reasoning"
)

type analysisLabel struct {
	Name      string `json:"name"`
	ChannelID int    `json:"channel_id,omitempty"`
}

type analysisCounts struct {
	Total         int   `json:"total"`
	Success       int   `json:"success"`
	Failure       int   `json:"failure"`
	ClientErrors  int   `json:"client_errors"`
	Cancelled     int   `json:"cancelled"`
	Interrupted   int   `json:"interrupted"`
	InputTokens   int64 `json:"input_tokens"`
	OutputTokens  int64 `json:"output_tokens"`
	ChargedQuota  int64 `json:"charged_quota"`
	RefundedQuota int64 `json:"refunded_quota"`
}

type ChannelAnalysisRow struct {
	analysisLabel
	analysisCounts
	ChannelStatus *int                 `json:"channel_status,omitempty"`
	ModelManaged  bool                 `json:"model_managed,omitempty"`
	Historical    bool                 `json:"historical,omitempty"`
	SuccessRate   *float64             `json:"success_rate"`
	CacheHitRate  *float64             `json:"cache_hit_rate"`
	Input         *[3]float64          `json:"input"`
	Output        *[3]float64          `json:"output"`
	TTFT          *[3]float64          `json:"ttft_ms"`
	TPOT          *[3]float64          `json:"tpot_ms"`
	E2E           *[3]float64          `json:"e2e_ms"`
	TPS           *[3]float64          `json:"tps"`
	Peak          *int                 `json:"peak"`
	Average       *float64             `json:"average"`
	TimedAttempts int                  `json:"timed_attempts"`
	RPM           float64              `json:"rpm"`
	HasChildren   bool                 `json:"has_children,omitempty"`
	Children      []ChannelAnalysisRow `json:"children,omitempty"`
}

type ChannelAnalysisQuery struct {
	model.LogFilter
	Keyword           string
	ModelRule         *int
	ByModel           bool
	Details           bool
	DetailModel       *string
	SuccessRateBelow  *float64
	TTFTP95Above      *float64
	ReadUntil         int64
	ReportSuccessRate bool
}

type analysisMetadata struct {
	StatusCode   int     `json:"status_code"`
	ErrorType    string  `json:"error_type"`
	ErrorCode    string  `json:"error_code"`
	ViolationFee bool    `json:"violation_fee"`
	EmptyFailure bool    `json:"empty_failure"`
	IsTask       bool    `json:"is_task"`
	TaskID       string  `json:"task_id"`
	PreConsumed  *int    `json:"pre_consumed_quota"`
	ActualQuota  *int    `json:"actual_quota"`
	CacheTokens  *int    `json:"cache_tokens"`
	FRT          float64 `json:"frt"`
	Stream       struct {
		Status   string `json:"status"`
		End      string `json:"end_reason"`
		Response string `json:"response_status"`
	} `json:"stream_status"`
	Admin struct {
		Channels       []string `json:"use_channel"`
		Outcome        Outcome  `json:"attempt_outcome"`
		Cancelled      bool     `json:"attempt_cancelled"`
		Start          int64    `json:"attempt_start_ms"`
		End            int64    `json:"attempt_end_ms"`
		TTFT           float64  `json:"attempt_ttft_ms"`
		RequestedModel string   `json:"requested_model"`
	} `json:"admin_info"`
	ResponseModel struct {
		RequestedModel string `json:"requested_model"`
	} `json:"response_model"`
}

type analysisStats struct {
	analysisCounts
	Hits          int                  `json:"hits"`
	CacheSamples  int                  `json:"cache_samples"`
	Input         analysisDistribution `json:"input"`
	Output        analysisDistribution `json:"output"`
	TTFT          analysisDistribution `json:"ttft"`
	TPOT          analysisDistribution `json:"tpot"`
	E2E           analysisDistribution `json:"e2e"`
	TPS           analysisDistribution `json:"tps"`
	BusyMS        int64                `json:"busy_ms"`
	Peak          int                  `json:"peak"`
	TimedAttempts int                  `json:"timed_attempts"`
	CarryOut      int                  `json:"carry_out,omitempty"`
}

type analysisBucket struct {
	analysisStats
	starts, ends         []int64
	lateStarts, lateEnds []int64
	// Peak across disjoint windows is a maximum; across pairs in the same
	// window we only know the sum of their maxima, an upper bound.
	peaks   map[int64]int
	carries map[int64]int
}

type analysisPair struct {
	channel int
	name    string
}

func readAnalysisMetadata(log *model.Log) analysisMetadata {
	var meta analysisMetadata
	if log.Other != "" {
		_ = common.UnmarshalJsonStr(log.Other, &meta)
	}
	return meta
}

func (m *analysisMetadata) requestedModel(log *model.Log) string {
	return cmp.Or(m.Admin.RequestedModel, m.ResponseModel.RequestedModel, log.ModelName)
}

func (m *analysisMetadata) isAttempt(log *model.Log) bool {
	return log.Type != model.LogTypeRefund && !m.ViolationFee &&
		m.PreConsumed == nil && m.ActualQuota == nil && (m.TaskID == "" || m.IsTask)
}

func (m *analysisMetadata) contributes(log *model.Log, from, until int64) bool {
	if log.CreatedAt < until && (m.isAttempt(log) || log.Quota != 0 || log.PromptTokens != 0 || log.CompletionTokens != 0) {
		return true
	}
	return m.isAttempt(log) && m.Admin.Start > 0 && m.Admin.End > m.Admin.Start &&
		m.Admin.Start < until*1000 && m.Admin.End > from*1000
}

func (m *analysisMetadata) completedBeyondLookahead(log *model.Log) bool {
	return m.isAttempt(log) && m.Admin.Start > 0 && m.Admin.End > m.Admin.Start &&
		log.CreatedAt*1000-m.Admin.Start >= analysisLookahead*1000
}

func (b *analysisBucket) collect(log *model.Log, m *analysisMetadata, from, until int64, timingStoredSeparately bool) {
	if log.CreatedAt < until {
		switch log.Type {
		case model.LogTypeConsume:
			b.ChargedQuota += int64(log.Quota)
			b.InputTokens += int64(log.PromptTokens)
			b.OutputTokens += int64(log.CompletionTokens)
		case model.LogTypeRefund:
			b.RefundedQuota += int64(log.Quota)
		}
		if m.isAttempt(log) {
			b.record(log, m)
		}
	}
	if timingStoredSeparately || !m.isAttempt(log) {
		return
	}
	start, end := m.Admin.Start, m.Admin.End
	from *= 1000
	until *= 1000
	if start > 0 && end > start && start < until && end > from {
		b.starts = append(b.starts, max(start, from))
		b.ends = append(b.ends, min(end, until))
		b.TimedAttempts++
		// The same logged attempt will also be observed by the next window.
		if end > until && log.CreatedAt*1000 >= until {
			b.CarryOut++
		}
	}
}

func QueryChannelAnalysis(ctx context.Context, query ChannelAnalysisQuery) ([]ChannelAnalysisRow, ChannelAnalysisCoverage, error) {
	for range 2 {
		var rows []ChannelAnalysisRow
		var coverage ChannelAnalysisCoverage
		err := model.WithChannelAnalysisSnapshot(ctx, func(snapshot context.Context) (err error) {
			rows, coverage, err = queryChannelAnalysis(snapshot, query)
			return err
		})
		if err != nil || coverage.rawStart == 0 || !model.ChannelAnalysisUsesSeparateLogs() {
			return rows, coverage, err
		}
		// Raw reads also support a separate log database. Cleanup advances
		// this marker before its first delete, so retry any overlapping read.
		progress, err := model.GetChannelAnalysisProgress(ctx)
		if err != nil {
			return nil, coverage, err
		}
		if progress.RawLogsAvailableFrom <= max(coverage.rawStart, coverage.rawBoundary) {
			return rows, coverage, nil
		}
	}
	return nil, ChannelAnalysisCoverage{}, model.ErrChannelAnalysisBudget
}

func queryChannelAnalysis(ctx context.Context, query ChannelAnalysisQuery) ([]ChannelAnalysisRow, ChannelAnalysisCoverage, error) {
	var coverage ChannelAnalysisCoverage
	channels, metadataNames, err := model.GetChannelAnalysisConfig(ctx)
	if err != nil {
		return nil, coverage, err
	}
	keyword := strings.ToLower(query.Keyword)
	modelMatches := query.modelMatcher()
	channelByID := make(map[int]*model.Channel, len(channels))
	channelModels := make(map[int]map[string]struct{}, len(channels))
	managedModels := make(map[string]struct{})
	historicalNames := make(map[int]string)
	groups := make(map[analysisLabel]map[analysisLabel]*analysisBucket)
	overview := query.overview()
	totals := make(map[analysisLabel]*analysisBucket)
	hasChildren := make(map[analysisLabel]bool)
	pairBucket := func(channel analysisLabel, name string) *analysisBucket {
		parent, child := channel, analysisLabel{Name: name}
		if query.ByModel {
			parent, child = child, parent
		}
		if overview {
			if totals[parent] == nil {
				totals[parent] = &analysisBucket{}
			}
			hasChildren[parent] = true
			return totals[parent]
		}
		if groups[parent] == nil {
			groups[parent] = make(map[analysisLabel]*analysisBucket)
		}
		bucket := groups[parent][child]
		if bucket == nil {
			bucket = &analysisBucket{}
			groups[parent][child] = bucket
		}
		return bucket
	}
	var matchingChannels []int
	for i := range channels {
		if err := ctx.Err(); err != nil {
			return nil, coverage, err
		}
		channel := &channels[i]
		channelByID[channel.Id] = channel
		models := make(map[string]struct{})
		channelModels[channel.Id] = models
		matches := (query.Channel == 0 || query.Channel == channel.Id) &&
			strings.Contains(strings.ToLower(channel.Name), keyword)
		label := analysisLabel{ChannelID: channel.Id}
		if matches && keyword != "" {
			matchingChannels = append(matchingChannels, channel.Id)
		}
		if matches && !query.ByModel && !query.hasModelFilter() {
			groups[label] = make(map[analysisLabel]*analysisBucket)
		}
		for _, name := range channel.GetConfiguredModels() {
			models[name] = struct{}{}
			managedModels[name] = struct{}{}
			if matches && modelMatches(name) {
				pairBucket(label, name)
			}
		}
	}
	for _, name := range metadataNames {
		managedModels[name] = struct{}{}
		if query.ByModel && query.Channel == 0 && keyword == "" && modelMatches(name) {
			label := analysisLabel{Name: name}
			if groups[label] == nil {
				groups[label] = make(map[analysisLabel]*analysisBucket)
			}
		}
	}
	channelName := func(id int, snapshot string) string {
		if channel := channelByID[id]; channel != nil {
			return channel.Name
		}
		if historicalNames[id] == "" && snapshot != "" {
			historicalNames[id] = snapshot
		}
		return historicalNames[id]
	}
	filter := func(pair analysisPair, snapshot string) (string, bool) {
		snapshot = channelName(pair.channel, snapshot)
		name := analysisModelName(pair.name, channelModels[pair.channel])
		return name, modelMatches(name) && strings.Contains(strings.ToLower(snapshot), keyword)
	}
	coverage, err = queryAnalysisWindows(ctx, query, matchingChannels, func(identity model.ChannelAnalysisIdentity) bool {
		_, matches := filter(analysisPair{channel: identity.ChannelID, name: identity.ModelName}, identity.ChannelName)
		return matches
	}, func(pair analysisPair, snapshot string) *analysisBucket {
		name, matches := filter(pair, snapshot)
		if !matches {
			return nil
		}
		return pairBucket(analysisLabel{ChannelID: pair.channel}, name)
	}, func(label analysisLabel, snapshot string) *analysisBucket {
		channelName(label.ChannelID, snapshot)
		if totals[label] == nil {
			totals[label] = &analysisBucket{}
		}
		hasChildren[label] = true
		return totals[label]
	})
	if err != nil {
		return nil, coverage, err
	}

	seconds := coverage.CoveredSeconds
	for label := range totals {
		groups[label] = nil
	}
	results := make([]ChannelAnalysisRow, 0, len(groups))
	filterChildren := query.hasMetricFilter()
	for parent, children := range groups {
		if err := ctx.Err(); err != nil {
			return nil, coverage, err
		}
		var total analysisBucket
		if stored := totals[parent]; stored != nil {
			total = *stored
			total.deduplicateAttempts(coverage.starts)
		}
		var childRows []ChannelAnalysisRow
		for label, bucket := range children {
			if err := ctx.Err(); err != nil {
				return nil, coverage, err
			}
			bucket.deduplicateAttempts(coverage.starts)
			child := bucket.summary(label, seconds, query.ReportSuccessRate, !coverage.ConcurrencyUnavailable)
			total.merge(bucket)
			coverage.Approximate = coverage.Approximate || bucket.binned()
			if filterChildren && !query.matchesMetrics(child) {
				continue
			}
			channelID, name := parent.ChannelID, label.Name
			if query.ByModel {
				channelID, name = label.ChannelID, parent.Name
				if channel := channelByID[channelID]; channel != nil {
					child.ChannelStatus = &channel.Status
					child.Name = channel.Name
				} else {
					child.Name = historicalNames[channelID]
				}
			} else {
				_, child.ModelManaged = managedModels[name]
			}
			_, configured := channelModels[channelID][name]
			child.Historical = !configured
			childRows = append(childRows, child)
		}
		if filterChildren && len(childRows) == 0 {
			continue
		}
		slices.SortFunc(childRows, compareAnalysisRows)
		row := total.summary(parent, seconds, query.ReportSuccessRate, !coverage.ConcurrencyUnavailable)
		coverage.Approximate = coverage.Approximate || total.binned()
		row.Children = childRows
		row.HasChildren = hasChildren[parent]
		if query.ByModel {
			_, row.ModelManaged = managedModels[parent.Name]
			row.Historical = !row.ModelManaged
		} else if channel := channelByID[parent.ChannelID]; channel != nil {
			row.ChannelStatus = &channel.Status
			row.Name = channel.Name
		} else {
			row.Historical = true
			row.Name = historicalNames[parent.ChannelID]
		}
		results = append(results, row)
	}
	slices.SortFunc(results, compareAnalysisRows)
	return results, coverage, nil
}

func (q ChannelAnalysisQuery) hasModelFilter() bool {
	return q.ModelName != "" || q.DetailModel != nil
}

func (q ChannelAnalysisQuery) overview() bool {
	return !q.Details && q.Channel == 0 && q.Keyword == "" && !q.hasModelFilter() &&
		!q.hasMetricFilter() && q.EndTimestamp-q.StartTimestamp+1 > analysisDay
}

func (q ChannelAnalysisQuery) hasMetricFilter() bool {
	return q.SuccessRateBelow != nil || q.TTFTP95Above != nil
}

func (q ChannelAnalysisQuery) matchesMetrics(row ChannelAnalysisRow) bool {
	if q.SuccessRateBelow != nil && (row.SuccessRate == nil || *row.SuccessRate >= *q.SuccessRateBelow) {
		return false
	}
	return q.TTFTP95Above == nil || (row.TTFT != nil && row.TTFT[1]/1000 > *q.TTFTP95Above)
}

func analysisModelName(requested string, configured map[string]struct{}) string {
	if _, exact := configured[requested]; exact || len(configured) == 0 {
		return requested
	}
	fallback := ratio_setting.RoutingMatchModelName(requested)
	if _, ok := configured[fallback]; ok {
		return fallback
	}
	// DeepSeek's adapter handles its effort tails separately from routing.
	if base, _, _, ok := reasoning.ParseDeepSeekV4ThinkingSuffix(fallback); ok &&
		!model_setting.ShouldPreserveThinkingSuffix(requested) &&
		!model_setting.ShouldPreserveThinkingSuffix(fallback) {
		if _, ok := configured[base]; ok {
			return base
		}
	}
	return requested
}

func (q ChannelAnalysisQuery) modelMatcher() func(string) bool {
	if q.DetailModel != nil {
		return func(name string) bool { return name == *q.DetailModel }
	}
	if q.ModelRule != nil {
		rule := model.Model{ModelName: q.ModelName, NameRule: *q.ModelRule}
		return rule.MatchesName
	}
	needle := strings.ToLower(q.ModelName)
	if len(needle) == 1 {
		return func(name string) bool { return strings.ToLower(name) == needle }
	}
	return func(name string) bool { return strings.Contains(strings.ToLower(name), needle) }
}

func compareAnalysisRows(a, b ChannelAnalysisRow) int {
	return cmp.Or(cmp.Compare(b.Total, a.Total), cmp.Compare(a.ChannelID, b.ChannelID), cmp.Compare(a.Name, b.Name))
}

func (m *analysisMetadata) outcome(logType int) Outcome {
	if m.Admin.Outcome != "" {
		// A charged stream can end normally at the transport level without
		// returning any output.
		if m.Admin.Outcome == OutcomeSuccess && m.EmptyFailure {
			return OutcomeFailure
		}
		return m.Admin.Outcome
	}
	// Historical logs predate the recorded classifier result.
	switch {
	case m.cancelled():
		return OutcomeIgnored
	case logType == model.LogTypeError:
		local := m.ErrorType == string(types.ErrorTypeNewAPIError)
		return classifyFailure(local, m.ErrorCode, m.ErrorType, m.StatusCode)
	case m.Stream.Status == "error" || m.Stream.Response == "failed":
		return OutcomeFailure
	default:
		return OutcomeSuccess
	}
}

func (m *analysisMetadata) cancelled() bool {
	return m.Admin.Cancelled || m.StatusCode == 499 || m.Stream.End == "client_gone" ||
		m.Stream.End == "ping_fail" || m.Stream.Response == "cancelled"
}

func (b *analysisBucket) record(log *model.Log, m *analysisMetadata) {
	b.Total++
	switch m.outcome(log.Type) {
	case OutcomeIgnored:
		if m.cancelled() {
			b.Cancelled++
		} else {
			b.ClientErrors++
		}
		return
	case OutcomeFailure:
		b.Failure++
		if log.Type == model.LogTypeConsume && !m.IsTask {
			b.Interrupted++
		}
		return
	}
	b.Success++
	if m.CacheTokens != nil {
		b.CacheSamples++
		if *m.CacheTokens > 0 {
			b.Hits++
		}
	}
	if log.PromptTokens > 0 || log.CompletionTokens > 0 {
		b.Input.add(float64(log.PromptTokens))
		b.Output.add(float64(log.CompletionTokens))
	}
	duration, first := float64(m.Admin.End-m.Admin.Start), m.Admin.TTFT
	if m.Admin.Start == 0 {
		// Old logs only have whole-request timing; it cannot be attributed
		// to the winning channel when other channels were tried first.
		if len(m.Admin.Channels) > 1 {
			return
		}
		duration, first = float64(log.UseTime)*1000, m.FRT
	}
	if duration > 0 {
		b.E2E.add(duration)
	}
	if !log.IsStream || first <= 0 {
		return
	}
	b.TTFT.add(first)
	if log.CompletionTokens > 1 && duration > first {
		perToken := (duration - first) / float64(log.CompletionTokens-1)
		b.TPOT.add(perToken)
		b.TPS.add(1000 / perToken)
	}
}

func (b *analysisStats) merge(child *analysisStats) {
	b.Total += child.Total
	b.Success += child.Success
	b.Failure += child.Failure
	b.ClientErrors += child.ClientErrors
	b.Cancelled += child.Cancelled
	b.Interrupted += child.Interrupted
	b.InputTokens += child.InputTokens
	b.OutputTokens += child.OutputTokens
	b.ChargedQuota += child.ChargedQuota
	b.RefundedQuota += child.RefundedQuota
	b.Hits += child.Hits
	b.CacheSamples += child.CacheSamples
	b.Input.merge(&child.Input)
	b.Output.merge(&child.Output)
	b.TTFT.merge(&child.TTFT)
	b.TPOT.merge(&child.TPOT)
	b.E2E.merge(&child.E2E)
	b.TPS.merge(&child.TPS)
	b.BusyMS += child.BusyMS
	b.TimedAttempts += child.TimedAttempts
	b.Peak = max(b.Peak, child.Peak)
}

func (b *analysisStats) binned() bool {
	return b.Input.Bins != nil || b.Output.Bins != nil || b.TTFT.Bins != nil ||
		b.TPOT.Bins != nil || b.E2E.Bins != nil || b.TPS.Bins != nil
}

func (b *analysisBucket) merge(child *analysisBucket) {
	b.analysisStats.merge(&child.analysisStats)
	for window, peak := range child.peaks {
		if b.peaks == nil {
			b.peaks = make(map[int64]int)
		}
		b.peaks[window] += peak
	}
	b.starts = append(b.starts, child.starts...)
	b.ends = append(b.ends, child.ends...)
	b.lateStarts = append(b.lateStarts, child.lateStarts...)
	b.lateEnds = append(b.lateEnds, child.lateEnds...)
}

func (b *analysisBucket) deduplicateAttempts(starts map[int64]bool) {
	for end, count := range b.carries {
		if starts[end] {
			b.TimedAttempts -= count
		}
	}
}

func (b *analysisBucket) summary(label analysisLabel, seconds int64, reportSuccessRate, reportConcurrency bool) ChannelAnalysisRow {
	row := ChannelAnalysisRow{analysisLabel: label, analysisCounts: b.analysisCounts}
	if seconds > 0 {
		row.RPM = float64(row.Total) * 60 / float64(seconds)
	}
	if count := row.Success + row.Failure; reportSuccessRate && count > 0 {
		row.SuccessRate = new(100 * float64(row.Success) / float64(count))
	}
	if b.CacheSamples > 0 {
		row.CacheHitRate = new(100 * float64(b.Hits) / float64(b.CacheSamples))
	}
	row.Input, row.Output = b.Input.percentiles(), b.Output.percentiles()
	row.TTFT, row.TPOT = b.TTFT.percentiles(), b.TPOT.percentiles()
	row.E2E, row.TPS = b.E2E.percentiles(), b.TPS.percentiles()
	if !reportConcurrency || b.TimedAttempts == 0 || seconds <= 0 {
		return row
	}
	latePeak, _ := analysisConcurrency(b.lateStarts, b.lateEnds)
	// The child bucket is merged into its parent after summary; sorting a
	// concatenation must not overwrite its original intervals.
	starts, ends := b.starts, b.ends
	if len(b.lateStarts) != 0 {
		starts = slices.Concat(starts, b.lateStarts)
		ends = slices.Concat(ends, b.lateEnds)
	}
	rawPeak, rawBusy := analysisConcurrency(starts, ends)
	row.TimedAttempts = b.TimedAttempts
	peak := rawPeak
	for _, windowPeak := range b.peaks {
		peak = max(peak, windowPeak+latePeak)
	}
	row.Peak = &peak
	row.Average = new(float64(rawBusy+b.BusyMS) / float64(seconds*1000))
	return row
}

func analysisConcurrency(starts, ends []int64) (peak int, busyMS int64) {
	slices.Sort(starts)
	slices.Sort(ends)
	finished := 0
	for i, start := range starts {
		for ends[finished] <= start {
			finished++
		}
		peak = max(peak, i+1-finished)
		busyMS += ends[i] - start
	}
	return peak, busyMS
}

func percentiles(values []float64) *[3]float64 {
	if len(values) == 0 {
		return nil
	}
	slices.Sort(values)
	var result [3]float64
	for i, quantile := range [...]float64{0.5, 0.95, 0.99} {
		pos := quantile * float64(len(values)-1)
		lo, hi := int(pos), int(math.Ceil(pos))
		result[i] = values[lo] + (values[hi]-values[lo])*(pos-float64(lo))
	}
	return &result
}
