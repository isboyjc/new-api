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

type ChannelAnalysisRow struct {
	analysisLabel
	ChannelStatus *int                 `json:"channel_status,omitempty"`
	ModelManaged  bool                 `json:"model_managed,omitempty"`
	Historical    bool                 `json:"historical,omitempty"`
	Total         int                  `json:"total"`
	Success       int                  `json:"success"`
	Failure       int                  `json:"failure"`
	ClientErrors  int                  `json:"client_errors"`
	Cancelled     int                  `json:"cancelled"`
	Interrupted   int                  `json:"interrupted"`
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
	Children      []ChannelAnalysisRow `json:"children,omitempty"`
}

type ChannelAnalysisQuery struct {
	model.LogFilter
	Keyword           string
	ModelRule         *int
	ByModel           bool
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

type analysisBucket struct {
	row                                 ChannelAnalysisRow
	hits, cacheSamples                  int
	input, output, ttft, tpot, e2e, tps []float64
	starts, ends                        []int64
}

func QueryChannelAnalysis(ctx context.Context, query ChannelAnalysisQuery) ([]ChannelAnalysisRow, error) {
	channels, metadataNames, err := model.GetChannelAnalysisConfig(ctx)
	if err != nil {
		return nil, err
	}
	keyword := strings.ToLower(query.Keyword)
	modelMatches := query.modelMatcher()
	channelByID := make(map[int]*model.Channel, len(channels))
	channelModels := make(map[int]map[string]struct{}, len(channels))
	managedModels := make(map[string]struct{})
	groups := make(map[analysisLabel]map[analysisLabel]*analysisBucket)
	pairBucket := func(channel analysisLabel, name string) *analysisBucket {
		parent, child := channel, analysisLabel{Name: name}
		if query.ByModel {
			parent, child = child, parent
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
			return nil, err
		}
		channel := &channels[i]
		channelByID[channel.Id] = channel
		models := make(map[string]struct{})
		channelModels[channel.Id] = models
		matches := (query.Channel == 0 || query.Channel == channel.Id) &&
			strings.Contains(strings.ToLower(channel.Name), keyword)
		label := analysisLabel{Name: channel.Name, ChannelID: channel.Id}
		if matches && keyword != "" {
			matchingChannels = append(matchingChannels, channel.Id)
		}
		if matches && !query.ByModel && query.ModelName == "" {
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
	if keyword != "" && len(matchingChannels) == 0 {
		return []ChannelAnalysisRow{}, nil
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
	from, until := query.StartTimestamp*1000, (query.EndTimestamp+1)*1000
	err = model.StreamChannelAnalysis(ctx, query.LogFilter, query.ReadUntil, matchingChannels, func(log *model.Log) {
		var meta analysisMetadata
		if log.Other != "" {
			_ = common.UnmarshalJsonStr(log.Other, &meta)
		}
		// Both task submissions and later quota adjustments can be consume logs.
		if meta.ViolationFee || meta.PreConsumed != nil || meta.ActualQuota != nil || (meta.TaskID != "" && !meta.IsTask) {
			return
		}
		start, end := meta.Admin.Start, meta.Admin.End
		overlaps := start > 0 && end > start && start < until && end > from
		inWindow := log.CreatedAt <= query.EndTimestamp
		if !inWindow && !overlaps {
			return
		}
		requested := cmp.Or(meta.Admin.RequestedModel, meta.ResponseModel.RequestedModel, log.ModelName)
		name := analysisModelName(requested, channelModels[log.ChannelId])
		if !modelMatches(name) {
			return
		}
		label := analysisLabel{ChannelID: log.ChannelId}
		if channel := channelByID[log.ChannelId]; channel != nil {
			label.Name = channel.Name
		}
		bucket := pairBucket(label, name)
		if overlaps {
			bucket.starts = append(bucket.starts, max(start, from))
			bucket.ends = append(bucket.ends, min(end, until))
		}
		if inWindow {
			bucket.record(log, &meta)
		}
	})
	if err != nil {
		return nil, err
	}

	seconds := query.EndTimestamp - query.StartTimestamp + 1
	results := make([]ChannelAnalysisRow, 0, len(groups))
	for parent, children := range groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var total analysisBucket
		for label, bucket := range children {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			child := bucket.summary(label, seconds, query.ReportSuccessRate)
			channelID, name := parent.ChannelID, label.Name
			if query.ByModel {
				channelID, name = label.ChannelID, parent.Name
				if channel := channelByID[channelID]; channel != nil {
					child.ChannelStatus = &channel.Status
				}
			} else {
				_, child.ModelManaged = managedModels[name]
			}
			_, configured := channelModels[channelID][name]
			child.Historical = !configured
			total.row.Children = append(total.row.Children, child)
			total.merge(bucket)
		}
		slices.SortFunc(total.row.Children, compareAnalysisRows)
		row := total.summary(parent, seconds, query.ReportSuccessRate)
		if query.ByModel {
			_, row.ModelManaged = managedModels[parent.Name]
			row.Historical = !row.ModelManaged
		} else if channel := channelByID[parent.ChannelID]; channel != nil {
			row.ChannelStatus = &channel.Status
		} else {
			row.Historical = true
		}
		results = append(results, row)
	}
	slices.SortFunc(results, compareAnalysisRows)
	return results, nil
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
	b.row.Total++
	switch m.outcome(log.Type) {
	case OutcomeIgnored:
		if m.cancelled() {
			b.row.Cancelled++
		} else {
			b.row.ClientErrors++
		}
		return
	case OutcomeFailure:
		b.row.Failure++
		if log.Type == model.LogTypeConsume && !m.IsTask {
			b.row.Interrupted++
		}
		return
	}
	b.row.Success++
	if m.CacheTokens != nil {
		b.cacheSamples++
		if *m.CacheTokens > 0 {
			b.hits++
		}
	}
	if log.PromptTokens > 0 || log.CompletionTokens > 0 {
		b.input = append(b.input, float64(log.PromptTokens))
		b.output = append(b.output, float64(log.CompletionTokens))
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
		b.e2e = append(b.e2e, duration)
	}
	if !log.IsStream || first <= 0 {
		return
	}
	b.ttft = append(b.ttft, first)
	if log.CompletionTokens > 1 && duration > first {
		perToken := (duration - first) / float64(log.CompletionTokens-1)
		b.tpot = append(b.tpot, perToken)
		b.tps = append(b.tps, 1000/perToken)
	}
}

// Merge observations, not percentiles or concurrency peaks.
func (b *analysisBucket) merge(child *analysisBucket) {
	b.row.Total += child.row.Total
	b.row.Success += child.row.Success
	b.row.Failure += child.row.Failure
	b.row.ClientErrors += child.row.ClientErrors
	b.row.Cancelled += child.row.Cancelled
	b.row.Interrupted += child.row.Interrupted
	b.hits += child.hits
	b.cacheSamples += child.cacheSamples
	b.input = append(b.input, child.input...)
	b.output = append(b.output, child.output...)
	b.ttft = append(b.ttft, child.ttft...)
	b.tpot = append(b.tpot, child.tpot...)
	b.e2e = append(b.e2e, child.e2e...)
	b.tps = append(b.tps, child.tps...)
	b.starts = append(b.starts, child.starts...)
	b.ends = append(b.ends, child.ends...)
}

func (b *analysisBucket) summary(label analysisLabel, seconds int64, reportSuccessRate bool) ChannelAnalysisRow {
	row := b.row
	row.analysisLabel = label
	row.RPM = float64(row.Total) * 60 / float64(seconds)
	if count := row.Success + row.Failure; reportSuccessRate && count > 0 {
		row.SuccessRate = new(100 * float64(row.Success) / float64(count))
	}
	if b.cacheSamples > 0 {
		row.CacheHitRate = new(100 * float64(b.hits) / float64(b.cacheSamples))
	}
	row.Input, row.Output = percentiles(b.input), percentiles(b.output)
	row.TTFT, row.TPOT = percentiles(b.ttft), percentiles(b.tpot)
	row.E2E, row.TPS = percentiles(b.e2e), percentiles(b.tps)
	row.TimedAttempts = len(b.starts)
	if row.TimedAttempts > 0 {
		slices.Sort(b.starts)
		slices.Sort(b.ends)
		var busyMS int64
		peak, finished := 0, 0
		for i, start := range b.starts {
			// Intervals are half-open: back-to-back attempts do not overlap.
			for b.ends[finished] <= start {
				finished++
			}
			peak = max(peak, i+1-finished)
			busyMS += b.ends[i] - start
		}
		row.Peak = &peak
		row.Average = new(float64(busyMS) / float64(seconds*1000))
	}
	return row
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
