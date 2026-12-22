package perfmetrics

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	kitreasoning "github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
)

const (
	analysisFiveMinutes     = int64(300)
	analysisHour            = int64(3600)
	analysisDay             = int64(86400)
	analysisLookahead       = int64(300)
	analysisWriteDelay      = int64(300)
	analysisHistoryDays     = 31
	analysisMinuteRetention = 7 * analysisDay
	analysisHourRetention   = 90 * analysisDay
	analysisWritePageRows   = 2000
)

func ChannelAnalysisAggregationEnabled() bool {
	return common.GetEnvOrDefaultBool("CHANNEL_ANALYSIS_AGGREGATION_ENABLED", true)
}

func analysisReadyUntil(now int64) int64 {
	return (now - analysisLookahead - analysisWriteDelay) / analysisFiveMinutes * analysisFiveMinutes
}

func analysisDayStart(timestamp int64) time.Time {
	local := time.Unix(timestamp, 0).In(time.Local)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location())
}

func nextAnalysisHour(timestamp int64) int64 {
	day := analysisDayStart(timestamp)
	elapsed := time.Unix(timestamp, 0).Sub(day)
	return min(day.Add(elapsed.Truncate(time.Hour)+time.Hour).Unix(), day.AddDate(0, 0, 1).Unix())
}

func analysisDailyReadyUntil(now time.Time) int64 {
	day := analysisDayStart(now.Unix())
	if now.Before(time.Date(day.Year(), day.Month(), day.Day(), 3, 0, 0, 0, day.Location())) {
		day = day.AddDate(0, 0, -1)
	}
	return day.Unix()
}

func analysisRawLogBoundary(progress model.ChannelAnalysisProgress, now time.Time) int64 {
	return max(progress.RawLogsAvailableFrom, model.ChannelAnalysisLogTTLBoundary(now))
}

func PrepareChannelAnalysisLogCleanup(ctx context.Context, target int64, now time.Time) error {
	progress, err := model.GetChannelAnalysisProgress(ctx)
	if err != nil {
		return err
	}
	historyStart := analysisDayStart(now.Unix()).AddDate(0, 0, -analysisHistoryDays).Unix()
	safeUntil := max(historyStart, progress.ProcessedUntil, analysisRawLogBoundary(progress, now))
	if ChannelAnalysisAggregationEnabled() && target > safeUntil {
		return fmt.Errorf("channel analysis has not summarized logs through %s, retry log cleanup after aggregation catches up", time.Unix(target, 0).In(time.Local).Format(time.RFC3339))
	}
	return model.RecordChannelAnalysisLogCleanup(ctx, target)
}

// Each batch commits independently so a stopped task resumes at its cursor.
func AdvanceChannelAnalysis(ctx context.Context, now time.Time, report func(int, int)) error {
	readyUntil := analysisReadyUntil(now.Unix())
	progress, err := model.GetChannelAnalysisProgress(ctx)
	if err != nil {
		return err
	}
	rawFrom := min(analysisRawLogBoundary(progress, now), readyUntil)
	build, err := model.GetChannelAnalysisBuild(ctx, 0)
	if err != nil {
		return err
	}
	if progress.ProcessedUntil == 0 {
		earliest, err := model.EarliestChannelAnalysisLog(ctx)
		if err != nil {
			return err
		}
		from := analysisDayStart(now.Unix()).AddDate(0, 0, -analysisHistoryDays).Unix()
		if earliest > 0 {
			from = max(from, earliest/analysisFiveMinutes*analysisFiveMinutes)
		} else {
			from = readyUntil
		}
		progress.ID = 1
		progress.AvailableFrom = max(rawFrom, min(from, readyUntil))
		progress.ProcessedUntil = progress.AvailableFrom
		if err := model.SaveChannelAnalysisWindows(ctx, nil, nil, nil, &progress); err != nil {
			return err
		}
	} else if progress.ProcessedUntil < rawFrom {
		// Advance past lost raw logs without marking the gap as covered.
		if build.End != 0 {
			if err := model.DiscardChannelAnalysisRawBuild(ctx, build); err != nil {
				return err
			}
			build = model.ChannelAnalysisBuild{}
		}
		progress.ProcessedUntil = rawFrom
		if err := model.SaveChannelAnalysisWindows(ctx, nil, nil, nil, &progress); err != nil {
			return err
		}
	}
	channels, _, err := model.GetChannelAnalysisConfig(ctx)
	if err != nil {
		return err
	}
	names := make(map[int]string, len(channels))
	for _, channel := range channels {
		names[channel.Id] = channel.Name
	}
	latestHour, err := model.LatestChannelAnalysisWindow(ctx, analysisHour)
	if err != nil {
		return err
	}
	hourUntil := max(progress.AvailableFrom, latestHour.BucketEnd)
	minuteCutoff := now.Unix() - analysisMinuteRetention
	initial := progress.ProcessedUntil
	started := time.Now()
	total := max(0, int((readyUntil-initial)/analysisFiveMinutes))
	batchRows := max(1, common.GetEnvOrDefault("CHANNEL_ANALYSIS_BATCH_MAX_ROWS", 50000))
	batchBytes := max(1, common.GetEnvOrDefault("CHANNEL_ANALYSIS_BATCH_MAX_METADATA_MB", 32)) << 20
	rowsLeft, bytesLeft := 2*batchRows, 2*batchBytes
	for range 96 {
		if progress.ProcessedUntil >= readyUntil || time.Since(started) >= time.Minute || rowsLeft <= 0 || bytesLeft <= 0 {
			break
		}
		if build.End == 0 {
			from := progress.ProcessedUntil
			hourEnd := nextAnalysisHour(from)
			until := min(hourEnd, readyUntil)
			grain := analysisFiveMinutes
			// Skip fine windows that would already be past retention.
			if from == hourUntil && until == hourEnd && until <= minuteCutoff {
				grain = analysisHour
			}
			build = model.ChannelAnalysisBuild{Start: from, End: until, Output: grain}
		}
		budget := model.ChannelAnalysisReadBudget{
			MaxRows: min(analysisWritePageRows, batchRows, rowsLeft), MaxMetadataBytes: min(batchBytes, bytesLeft),
		}
		batchCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		complete, err := aggregateAnalysisPage(batchCtx, &build, now.Unix(), names, &progress, &budget)
		cancel()
		if err != nil {
			return err
		}
		rowsLeft -= budget.RowsRead
		bytesLeft -= budget.MetadataBytesRead
		if !complete {
			continue
		}
		if build.Output == analysisHour {
			hourUntil = build.End
		}
		build = model.ChannelAnalysisBuild{}
		if report != nil {
			report(int((progress.ProcessedUntil-initial)/analysisFiveMinutes), total)
		}
	}
	rollupBudget := model.ChannelAnalysisReadBudget{MaxRows: 2 * batchRows, MaxMetadataBytes: 2 * batchBytes}
	hourUntil, err = rollupAnalysisWindows(ctx, analysisFiveMinutes, analysisHour, hourUntil, progress.ProcessedUntil, now.Unix(), rollupBudget)
	if err != nil {
		return err
	}
	dayUntil, err := rollupAnalysisWindows(ctx, analysisHour, analysisDay, progress.AvailableFrom, min(hourUntil, analysisDailyReadyUntil(now)), now.Unix(), rollupBudget)
	if err != nil {
		return err
	}
	if err := model.PruneChannelAnalysisWindows(ctx, analysisFiveMinutes, min(hourUntil, minuteCutoff)); err != nil {
		return err
	}
	return model.PruneChannelAnalysisWindows(ctx, analysisHour, min(dayUntil, now.Unix()-analysisHourRetention))
}

func aggregateAnalysisPage(ctx context.Context, build *model.ChannelAnalysisBuild, updatedAt int64, names map[int]string, progress *model.ChannelAnalysisProgress, budget *model.ChannelAnalysisReadBudget) (bool, error) {
	from, until, grain := build.Start, build.End, build.Output
	windows := make([]model.ChannelAnalysisWindow, 0, 12)
	buckets := make([]map[analysisPair]*analysisBucket, 0, 12)
	for start := from; start < until; {
		end := until
		if grain == analysisFiveMinutes {
			end = min(end, (start/grain+1)*grain)
		}
		windows = append(windows, model.ChannelAnalysisWindow{
			Grain: grain, BucketStart: start, BucketEnd: end, UpdatedAt: updatedAt, HasOverview: true,
		})
		buckets = append(buckets, make(map[analysisPair]*analysisBucket))
		start = end
	}
	var attempts []model.ChannelAnalysisAttempt
	cursor, complete, err := model.ReadChannelAnalysisLogPage(ctx, from, until+analysisLookahead, build.LogCursor, budget, func(log *model.Log) {
		meta := readAnalysisMetadata(log)
		pair := analysisPair{channel: log.ChannelId, name: meta.requestedModel(log)}
		late := meta.completedBeyondLookahead(log)
		if late {
			if log.CreatedAt >= until {
				return
			}
			attempts = append(attempts, model.ChannelAnalysisAttempt{
				CompletedAt: log.CreatedAt, StartMS: meta.Admin.Start, EndMS: meta.Admin.End,
				ChannelID: pair.channel, ChannelName: names[pair.channel], ModelName: pair.name, ModelKey: analysisModelKey(pair.name),
			})
		}
		for i, window := range windows {
			if log.CreatedAt < window.BucketStart || log.CreatedAt >= window.BucketEnd+analysisLookahead ||
				(late && log.CreatedAt >= window.BucketEnd) ||
				!meta.contributes(log, window.BucketStart, window.BucketEnd) {
				continue
			}
			bucket := buckets[i][pair]
			if bucket == nil {
				bucket = &analysisBucket{}
				buckets[i][pair] = bucket
			}
			bucket.collect(log, &meta, window.BucketStart, window.BucketEnd, late)
		}
	})
	if err != nil {
		return false, err
	}
	var rows []model.ChannelAnalysisAggregate
	for i, pairs := range buckets {
		totals := make(map[analysisPair]*analysisBucket)
		for pair, bucket := range pairs {
			channelTotal := analysisPair{channel: pair.channel}
			if totals[channelTotal] == nil {
				totals[channelTotal] = &analysisBucket{}
			}
			totals[channelTotal].merge(bucket)
			totals[channelTotal].CarryOut += bucket.CarryOut
			if !potentialAnalysisAlias(pair.name) {
				modelTotal := analysisPair{name: pair.name}
				if totals[modelTotal] == nil {
					totals[modelTotal] = &analysisBucket{}
				}
				totals[modelTotal].merge(bucket)
				totals[modelTotal].CarryOut += bucket.CarryOut
			}
		}
		for pair, bucket := range totals {
			// Channel-overview and pair rows have distinct keys even for
			// historical logs with no model name.
			bucket.Peak, bucket.BusyMS = analysisConcurrency(bucket.starts, bucket.ends)
			row, err := encodeAnalysisAggregate(windows[i], pair, names[pair.channel], &bucket.analysisStats)
			if err != nil {
				return false, err
			}
			if pair.channel != 0 {
				row.ModelKey = ""
				row.Scope = model.ChannelAnalysisChannelTotal
			} else {
				row.Scope = model.ChannelAnalysisModelTotal
			}
			rows = append(rows, row)
		}
		for pair, bucket := range pairs {
			bucket.Peak, bucket.BusyMS = analysisConcurrency(bucket.starts, bucket.ends)
			row, err := encodeAnalysisAggregate(windows[i], pair, names[pair.channel], &bucket.analysisStats)
			if err != nil {
				return false, err
			}
			if potentialAnalysisAlias(pair.name) {
				row.Scope = model.ChannelAnalysisAlias
			}
			rows = append(rows, row)
		}
	}
	if build.LogCursor.CreatedAt != 0 {
		if err := mergeStagedAnalysisRows(ctx, rows, true); err != nil {
			return false, err
		}
	}
	next := *build
	next.LogCursor = cursor
	if !complete {
		if err := model.SaveChannelAnalysisPage(ctx, nil, rows, attempts, nil, &next); err != nil {
			return false, err
		}
		*build = next
		return false, nil
	}
	published := *progress
	published.ProcessedUntil = until
	if err := model.SaveChannelAnalysisPage(ctx, windows, rows, attempts, &published, &next); err != nil {
		return false, err
	}
	*progress = published
	return true, nil
}

func rollupAnalysisWindows(ctx context.Context, source, target, availableFrom, readyUntil, updatedAt int64, budget model.ChannelAnalysisReadBudget) (int64, error) {
	latest, err := model.LatestChannelAnalysisWindow(ctx, target)
	if err != nil {
		return 0, err
	}
	from := max(availableFrom, latest.BucketEnd)
	build, err := model.GetChannelAnalysisBuild(ctx, target)
	if err != nil {
		return from, err
	}
	for range 96 {
		if from >= readyUntil || budget.RowsRead >= budget.MaxRows || budget.MetadataBytesRead >= budget.MaxMetadataBytes {
			break
		}
		until := build.End
		if until == 0 {
			until = nextAnalysisHour(from)
			if target == analysisDay {
				until = analysisDayStart(from).AddDate(0, 0, 1).Unix()
			}
		}
		if until > readyUntil {
			break
		}
		windows, err := model.ListChannelAnalysisWindows(ctx, from, until, source)
		if err != nil {
			return from, err
		}
		selected := make([]model.ChannelAnalysisWindow, 0, len(windows))
		var end int64
		for _, window := range windows {
			if window.Grain != source {
				continue
			}
			if len(selected) > 0 && window.BucketStart != end {
				break
			}
			selected = append(selected, window)
			end = window.BucketEnd
		}
		if len(selected) == 0 {
			next, err := model.NextChannelAnalysisWindow(ctx, source, until, readyUntil)
			if err != nil {
				return from, err
			}
			if next.BucketEnd == 0 {
				return readyUntil, nil
			}
			from = next.BucketStart
			continue
		}
		if build.End == 0 {
			build = model.ChannelAnalysisBuild{Grain: target, Start: selected[0].BucketStart, End: end, Output: target}
		}
		from = build.Start
		page := model.ChannelAnalysisReadBudget{
			MaxRows:          min(analysisWritePageRows, budget.MaxRows-budget.RowsRead),
			MaxMetadataBytes: budget.MaxMetadataBytes - budget.MetadataBytesRead,
		}
		pageCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		complete, err := rollupAnalysisPage(pageCtx, &build, selected, updatedAt, &page)
		cancel()
		if err != nil {
			return from, fmt.Errorf("channel analysis rollup (%ds to %ds) at %s: %w",
				source, target, time.Unix(from, 0).In(time.Local).Format(time.RFC3339), err)
		}
		budget.RowsRead += page.RowsRead
		budget.MetadataBytesRead += page.MetadataBytesRead
		if complete {
			from = build.End
			build = model.ChannelAnalysisBuild{}
		}
	}
	return from, nil
}

func rollupAnalysisPage(ctx context.Context, build *model.ChannelAnalysisBuild, source []model.ChannelAnalysisWindow, updatedAt int64, budget *model.ChannelAnalysisReadBudget) (bool, error) {
	window := model.ChannelAnalysisWindow{
		Grain: build.Output, BucketStart: build.Start, BucketEnd: build.End, UpdatedAt: updatedAt, HasOverview: true,
	}
	for _, part := range source {
		window.HasOverview = window.HasOverview && part.HasOverview
	}
	type entry struct {
		row   model.ChannelAnalysisAggregate
		stats analysisStats
	}
	entries := make(map[model.ChannelAnalysisAggregateCursor]*entry)
	lastStart := source[len(source)-1].BucketStart
	cursor, complete, err := model.ReadChannelAnalysisAggregatePage(ctx, source, build.RowsCursor, budget, func(row model.ChannelAnalysisAggregate) error {
		if !window.HasOverview && (row.ChannelID == 0 || row.ModelKey == "") {
			return nil
		}
		var stats analysisStats
		if err := common.Unmarshal(row.Metrics, &stats); err != nil {
			return err
		}
		if row.BucketStart != lastStart {
			stats.TimedAttempts -= stats.CarryOut
			stats.CarryOut = 0
		}
		key := model.ChannelAnalysisAggregateCursor{ChannelID: row.ChannelID, ModelKey: row.ModelKey}
		current := entries[key]
		if current == nil {
			row.Grain, row.BucketStart = window.Grain, window.BucketStart
			current = &entry{row: row}
			entries[key] = current
		} else if row.ChannelName != "" {
			current.row.ChannelName = row.ChannelName
		}
		current.stats.merge(&stats)
		current.stats.CarryOut += stats.CarryOut
		return nil
	})
	if err != nil {
		return false, err
	}
	rows := make([]model.ChannelAnalysisAggregate, 0, len(entries))
	for _, current := range entries {
		current.row.Metrics, err = common.Marshal(&current.stats)
		if err != nil {
			return false, err
		}
		rows = append(rows, current.row)
	}
	if build.RowsCursor.BucketStart != 0 {
		if err := mergeStagedAnalysisRows(ctx, rows, false); err != nil {
			return false, err
		}
	}
	next := *build
	next.RowsCursor = cursor
	var published []model.ChannelAnalysisWindow
	if complete {
		published = []model.ChannelAnalysisWindow{window}
	}
	if err := model.SaveChannelAnalysisPage(ctx, published, rows, nil, nil, &next); err != nil {
		return false, err
	}
	*build = next
	return complete, nil
}

func mergeStagedAnalysisRows(ctx context.Context, rows []model.ChannelAnalysisAggregate, sameWindow bool) error {
	staged, err := model.ReadStagedChannelAnalysisRows(ctx, rows)
	if err != nil {
		return err
	}
	key := func(row model.ChannelAnalysisAggregate) model.ChannelAnalysisAggregateCursor {
		return model.ChannelAnalysisAggregateCursor{BucketStart: row.BucketStart, ChannelID: row.ChannelID, ModelKey: row.ModelKey}
	}
	byKey := make(map[model.ChannelAnalysisAggregateCursor][]byte, len(staged))
	for _, row := range staged {
		byKey[key(row)] = row.Metrics
	}
	for i := range rows {
		old := byKey[key(rows[i])]
		if old == nil {
			continue
		}
		var previous, page analysisStats
		if err := common.Unmarshal(old, &previous); err != nil {
			return err
		}
		if err := common.Unmarshal(rows[i].Metrics, &page); err != nil {
			return err
		}
		peak := previous.Peak + page.Peak
		previous.merge(&page)
		previous.CarryOut += page.CarryOut
		if sameWindow {
			// The page intervals may overlap. Their summed peaks are an
			// upper bound, while total busy time remains exactly additive.
			previous.Peak = peak
		}
		rows[i].Metrics, err = common.Marshal(&previous)
		if err != nil {
			return err
		}
	}
	return nil
}

// A model that can be mapped differently by live channel settings must keep
// its channel identity in a model overview.
func potentialAnalysisAlias(name string) bool {
	if strings.Contains(name, "@") || strings.HasPrefix(name, "gpt-4-gizmo") || strings.HasPrefix(name, "gpt-4o-gizmo") {
		return true
	}
	if _, _, _, ok := kitreasoning.ParseDeepSeekV4ThinkingSuffix(name); ok {
		return true
	}
	bare := name[strings.LastIndex(name, "/")+1:]
	switch {
	case strings.HasPrefix(bare, "claude-"):
		_, _, found, _ := kitreasoning.ParseClaudeModelSuffix(bare, true)
		return found
	case strings.HasPrefix(bare, "gemini-"):
		_, _, found, _ := kitreasoning.ParseGeminiModelSuffix(bare, true)
		return found || strings.Contains(bare, "-thinking-")
	default:
		effort, _ := kitreasoning.ParseOpenAIReasoningEffortFromModelSuffix(bare, nil)
		return effort != ""
	}
}

func encodeAnalysisAggregate(window model.ChannelAnalysisWindow, pair analysisPair, channelName string, stats *analysisStats) (model.ChannelAnalysisAggregate, error) {
	metrics, err := common.Marshal(stats)
	return model.ChannelAnalysisAggregate{
		Grain: window.Grain, BucketStart: window.BucketStart,
		ChannelID: pair.channel, ChannelName: channelName,
		ModelKey: analysisModelKey(pair.name), ModelName: pair.name, Metrics: metrics,
	}, err
}

func analysisModelKey(name string) string {
	digest := sha256.Sum256([]byte(name))
	return hex.EncodeToString(digest[:])
}
