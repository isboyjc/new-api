package perfmetrics

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type ChannelAnalysisCoverage struct {
	AvailableFrom          int64   `json:"available_from"`
	AggregatedUntil        int64   `json:"aggregated_until"`
	UpdatedAt              int64   `json:"updated_at"`
	CoveredSeconds         int64   `json:"covered_seconds"`
	AggregatedSeconds      int64   `json:"aggregated_seconds"`
	MissingSeconds         int64   `json:"missing_seconds"`
	Backfilling            bool    `json:"backfilling"`
	Approximate            bool    `json:"approximate"`
	ConcurrencyUnavailable bool    `json:"concurrency_unavailable,omitempty"`
	Grains                 []int64 `json:"grains,omitempty"`
	AlignedStart           int64   `json:"aligned_start,omitempty"`
	AlignedEnd             int64   `json:"aligned_end,omitempty"`
	starts                 map[int64]bool
	rawStart               int64
	rawBoundary            int64
}

type analysisRange struct{ from, until int64 }

func queryAnalysisWindows(ctx context.Context, query ChannelAnalysisQuery, matchingChannels []int, matchesIdentity func(model.ChannelAnalysisIdentity) bool, bucketFor func(analysisPair, string) *analysisBucket, overviewBucket func(analysisLabel, string) *analysisBucket) (ChannelAnalysisCoverage, error) {
	coverage := ChannelAnalysisCoverage{starts: make(map[int64]bool)}
	from, until := query.StartTimestamp, query.EndTimestamp+1
	now := time.Now().Unix()
	progress, err := model.GetChannelAnalysisProgress(ctx)
	if err != nil {
		return coverage, err
	}
	rawFrom := analysisRawLogBoundary(progress, time.Unix(now, 0))
	coverage.rawBoundary = progress.RawLogsAvailableFrom
	coverage.AvailableFrom, coverage.AggregatedUntil = progress.AvailableFrom, progress.ProcessedUntil
	coverage.Backfilling = ChannelAnalysisAggregationEnabled() &&
		analysisReadyUntil(now)-progress.ProcessedUntil > analysisHour

	var selected []model.ChannelAnalysisWindow
	var gaps []analysisRange
	var covered []analysisRange
	cursor := from
	if progress.ProcessedUntil != 0 {
		windows, err := model.ListChannelAnalysisWindows(ctx, from, until, analysisDay)
		if err != nil {
			return coverage, err
		}
		for _, window := range windows {
			if window.BucketStart < cursor {
				continue
			}
			if cursor < window.BucketStart {
				gaps = append(gaps, analysisRange{cursor, window.BucketStart})
			}
			selected = append(selected, window)
			covered = append(covered, analysisRange{window.BucketStart, window.BucketEnd})
			coverage.starts[window.BucketStart] = true
			if !slices.Contains(coverage.Grains, window.Grain) {
				coverage.Grains = append(coverage.Grains, window.Grain)
			}
			cursor = window.BucketEnd
			coverage.AggregatedSeconds += window.BucketEnd - window.BucketStart
			coverage.UpdatedAt = max(coverage.UpdatedAt, window.UpdatedAt)
		}
	}
	if cursor < until {
		gaps = append(gaps, analysisRange{cursor, until})
	}
	coverage.CoveredSeconds = coverage.AggregatedSeconds
	ends := make(map[int64]int64, len(selected))
	for _, window := range selected {
		ends[window.BucketStart] = window.BucketEnd
	}
	rawChannels := make(map[int]struct{}, len(matchingChannels))
	for _, id := range matchingChannels {
		rawChannels[id] = struct{}{}
	}
	var modelsByChannel map[int][]string
	if query.hasModelFilter() || query.Keyword != "" {
		identities, err := model.ListChannelAnalysisIdentities(ctx, selected, query.Channel)
		if err != nil {
			return coverage, err
		}
		modelsByChannel = matchingAnalysisModels(identities, matchesIdentity)
	}
	merge := func(row model.ChannelAnalysisAggregate) error {
		var bucket *analysisBucket
		switch {
		case row.ChannelID == 0:
			bucket = overviewBucket(analysisLabel{Name: row.ModelName}, "")
		case row.ModelKey == "":
			bucket = overviewBucket(analysisLabel{ChannelID: row.ChannelID}, row.ChannelName)
		default:
			bucket = bucketFor(analysisPair{channel: row.ChannelID, name: row.ModelName}, row.ChannelName)
		}
		if bucket == nil {
			return nil
		}
		if query.Keyword != "" {
			rawChannels[row.ChannelID] = struct{}{}
		}
		var stats analysisStats
		if err := common.Unmarshal(row.Metrics, &stats); err != nil {
			return err
		}
		bucket.analysisStats.merge(&stats)
		if stats.CarryOut > 0 {
			if bucket.carries == nil {
				bucket.carries = make(map[int64]int)
			}
			bucket.carries[ends[row.BucketStart]] += stats.CarryOut
		}
		if stats.Peak > 0 {
			coverage.Approximate = true
			if bucket.peaks == nil {
				bucket.peaks = make(map[int64]int)
			}
			bucket.peaks[row.BucketStart] += stats.Peak
		}
		return nil
	}
	if err := readAnalysisAggregates(ctx, query, selected, modelsByChannel, merge); err != nil {
		return coverage, err
	}

	// Uncovered historical ranges must never send an unbounded scan back to
	// the log database. Only short edges and the live tail can use raw logs.
	rawCtx := ctx
	if model.ChannelAnalysisUsesSeparateLogs() {
		var cancel context.CancelFunc
		rawCtx, cancel = context.WithTimeout(ctx, time.Second)
		defer cancel()
	}
	partialAllowed := len(selected) != 0 || until-from > analysisDay
	var earliest int64
	if len(gaps) > 0 && gaps[0].from < coverage.AggregatedUntil {
		earliest, err = model.EarliestChannelAnalysisLog(rawCtx)
		if err != nil {
			if !partialAllowed {
				return coverage, err
			}
			gaps = nil
		}
	}
	matchingChannels = matchingChannels[:0]
	for id := range rawChannels {
		matchingChannels = append(matchingChannels, id)
	}
	var budget model.ChannelAnalysisReadBudget
	var modelHint string
	if query.DetailModel != nil {
		modelHint = *query.DetailModel
	} else if query.ModelRule != nil && *query.ModelRule == model.NameRuleExact {
		modelHint = query.ModelName
	}
	// Wildcard aliases can omit the trailing "-*" in the logged model.
	modelHint = strings.TrimSuffix(modelHint, "-*")
	if strings.HasPrefix(modelHint, "gemini-2.5-") {
		modelHint, _, _ = strings.Cut(modelHint, "-thinking-")
		modelHint = strings.TrimSuffix(modelHint, "-thinking")
	}
	var match func(*model.Log) bool
	if query.hasModelFilter() {
		match = func(log *model.Log) bool {
			meta := readAnalysisMetadata(log)
			return matchesIdentity(model.ChannelAnalysisIdentity{ChannelID: log.ChannelId, ModelName: meta.requestedModel(log)})
		}
	}
	for _, gap := range gaps {
		gap.from = max(gap.from, rawFrom)
		if gap.from < coverage.AggregatedUntil {
			if earliest == 0 {
				gap.from = coverage.AggregatedUntil
			} else {
				gap.from = max(gap.from, min(earliest, coverage.AggregatedUntil))
			}
		}
		maxRaw := analysisHour
		if !partialAllowed {
			maxRaw = analysisDay
		}
		if gap.until-gap.from > maxRaw {
			if gap.until < now-15*60 {
				continue
			}
			gap.from = gap.until - 15*60
		}
		if gap.from >= gap.until {
			continue
		}
		raw := make(map[analysisPair]*analysisBucket)
		if query.Keyword != "" && len(matchingChannels) == 0 {
			coverage.CoveredSeconds += gap.until - gap.from
			coverage.starts[gap.from] = true
			covered = append(covered, gap)
			continue
		}
		err := model.StreamChannelAnalysis(rawCtx, gap.from, min(query.ReadUntil+1, gap.until+analysisLookahead), query.Channel, matchingChannels, &budget, modelHint, match, func(log *model.Log) {
			meta := readAnalysisMetadata(log)
			if !meta.contributes(log, gap.from, gap.until) {
				return
			}
			pair := analysisPair{channel: log.ChannelId, name: meta.requestedModel(log)}
			bucket := raw[pair]
			if bucket == nil {
				bucket = &analysisBucket{}
				raw[pair] = bucket
			}
			timingStored := log.CreatedAt >= progress.AvailableFrom && log.CreatedAt < progress.ProcessedUntil &&
				meta.completedBeyondLookahead(log)
			bucket.collect(log, &meta, gap.from, gap.until, timingStored)
		})
		if err != nil && partialAllowed {
			break
		}
		if errors.Is(rawCtx.Err(), context.DeadlineExceeded) {
			return coverage, model.ErrChannelAnalysisBudget
		}
		if err != nil {
			return coverage, err
		}
		if coverage.rawStart == 0 || gap.from < coverage.rawStart {
			coverage.rawStart = gap.from
		}
		for pair, rawBucket := range raw {
			if bucket := bucketFor(pair, ""); bucket != nil {
				bucket.merge(rawBucket)
				if rawBucket.CarryOut > 0 {
					if bucket.carries == nil {
						bucket.carries = make(map[int64]int)
					}
					bucket.carries[gap.until] += rawBucket.CarryOut
				}
			}
		}
		coverage.CoveredSeconds += gap.until - gap.from
		coverage.starts[gap.from] = true
		covered = append(covered, gap)
	}
	if progress.ProcessedUntil != 0 && len(covered) != 0 {
		err := addLateAnalysisAttempts(ctx, query, progress, covered, matchesIdentity, bucketFor)
		if errors.Is(err, model.ErrChannelAnalysisBudget) {
			coverage.ConcurrencyUnavailable = true
		} else if err != nil {
			return coverage, err
		}
	}
	coverage.MissingSeconds = until - from - coverage.CoveredSeconds
	if coverage.MissingSeconds > 0 && progress.ProcessedUntil != 0 {
		if err := suggestAnalysisBounds(ctx, &coverage, from, until, now); err != nil {
			return coverage, err
		}
	}
	slices.Sort(coverage.Grains)
	return coverage, nil
}

func readAnalysisAggregates(ctx context.Context, query ChannelAnalysisQuery, selected []model.ChannelAnalysisWindow, modelsByChannel map[int][]string, merge func(model.ChannelAnalysisAggregate) error) error {
	var budget model.ChannelAnalysisReadBudget
	if query.overview() || (query.hasMetricFilter() && query.EndTimestamp-query.StartTimestamp+1 > analysisDay) {
		// Long queries can touch many daily aggregates even without raw logs.
		budget.MaxRows, budget.MaxMetadataBytes = 500000, 256<<20
	}
	if !query.overview() {
		return model.StreamChannelAnalysisAggregates(ctx, selected, query.Channel, modelsByChannel, false, query.ByModel, &budget, merge)
	}
	// On upgrade, previously published windows contain only pair rows.
	var overview, legacy []model.ChannelAnalysisWindow
	for _, window := range selected {
		if window.HasOverview {
			overview = append(overview, window)
		} else {
			legacy = append(legacy, window)
		}
	}
	if err := model.StreamChannelAnalysisAggregates(ctx, overview, 0, nil, true, query.ByModel, &budget, merge); err != nil {
		return err
	}
	return model.StreamChannelAnalysisAggregates(ctx, legacy, 0, nil, false, query.ByModel, &budget, merge)
}

func suggestAnalysisBounds(ctx context.Context, coverage *ChannelAnalysisCoverage, from, until, now int64) error {
	first, err := model.ChannelAnalysisEdgeWindow(ctx, from)
	if err != nil {
		return err
	}
	last, err := model.ChannelAnalysisEdgeWindow(ctx, until-1)
	if err != nil {
		return err
	}
	start, end := from, until-1
	if first.BucketStart != 0 && first.BucketStart < from {
		start = first.BucketStart
		if !slices.Contains(coverage.Grains, first.Grain) {
			coverage.Grains = append(coverage.Grains, first.Grain)
		}
	}
	if last.BucketEnd > until && last.BucketEnd-1 <= now {
		end = last.BucketEnd - 1
		if !slices.Contains(coverage.Grains, last.Grain) {
			coverage.Grains = append(coverage.Grains, last.Grain)
		}
	}
	if (start != from || end != until-1) && end-start <= 31*analysisDay {
		coverage.AlignedStart, coverage.AlignedEnd = start, end
	}
	return nil
}

func matchingAnalysisModels(identities []model.ChannelAnalysisIdentity, matchesIdentity func(model.ChannelAnalysisIdentity) bool) map[int][]string {
	modelsByChannel := make(map[int][]string)
	seen := make(map[analysisPair]bool, len(identities))
	for _, identity := range identities {
		if key := (analysisPair{channel: identity.ChannelID, name: identity.ModelKey}); !seen[key] && matchesIdentity(identity) {
			seen[key] = true
			modelsByChannel[identity.ChannelID] = append(modelsByChannel[identity.ChannelID], identity.ModelKey)
		}
	}
	return modelsByChannel
}

func addLateAnalysisAttempts(ctx context.Context, query ChannelAnalysisQuery, progress model.ChannelAnalysisProgress, covered []analysisRange, matchesIdentity func(model.ChannelAnalysisIdentity) bool, bucketFor func(analysisPair, string) *analysisBucket) error {
	slices.SortFunc(covered, func(a, b analysisRange) int { return cmp.Compare(a.from, b.from) })
	ranges := covered[:1]
	for _, part := range covered[1:] {
		last := &ranges[len(ranges)-1]
		if last.until == part.from {
			last.until = part.until
		} else {
			ranges = append(ranges, part)
		}
	}
	from, until := ranges[0].from, ranges[len(ranges)-1].until
	var modelsByChannel map[int][]string
	if query.hasModelFilter() || query.Keyword != "" {
		identities, err := model.ListChannelAnalysisAttemptIdentities(ctx, from, until, progress.AvailableFrom, progress.ProcessedUntil, query.Channel)
		if err != nil {
			return err
		}
		modelsByChannel = matchingAnalysisModels(identities, matchesIdentity)
	}
	attempts, err := model.ReadChannelAnalysisAttempts(ctx, from, until, progress.AvailableFrom, progress.ProcessedUntil, query.Channel, modelsByChannel)
	if err != nil {
		return err
	}
	for _, attempt := range attempts {
		i := sort.Search(len(ranges), func(i int) bool { return ranges[i].until*1000 > attempt.StartMS })
		var bucket *analysisBucket
		for ; i < len(ranges) && ranges[i].from*1000 < attempt.EndMS; i++ {
			if bucket == nil {
				bucket = bucketFor(analysisPair{channel: attempt.ChannelID, name: attempt.ModelName}, attempt.ChannelName)
				if bucket == nil {
					break
				}
				bucket.TimedAttempts++
			}
			bucket.lateStarts = append(bucket.lateStarts, max(ranges[i].from*1000, attempt.StartMS))
			bucket.lateEnds = append(bucket.lateEnds, min(ranges[i].until*1000, attempt.EndMS))
		}
	}
	return nil
}
