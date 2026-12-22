package model

import (
	"context"
	"sort"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A window exists even when no channels had traffic. Bounds are half-open.
type ChannelAnalysisWindow struct {
	Grain       int64 `gorm:"primaryKey;autoIncrement:false"`
	BucketStart int64 `gorm:"primaryKey;autoIncrement:false"`
	BucketEnd   int64 `gorm:"not null"`
	UpdatedAt   int64 `gorm:"not null;autoUpdateTime:false"`
	Retired     bool  `gorm:"not null;default:0"`
	HasOverview bool  `gorm:"not null;default:0"`
}

type ChannelAnalysisAggregate struct {
	Grain       int64  `gorm:"primaryKey;autoIncrement:false;index:idx_ca_channel_time,priority:2;index:idx_ca_scope_time,priority:2"`
	BucketStart int64  `gorm:"primaryKey;autoIncrement:false;index:idx_ca_channel_time,priority:3;index:idx_ca_scope_time,priority:3"`
	ChannelID   int    `gorm:"primaryKey;autoIncrement:false;index:idx_ca_channel_time,priority:1"`
	ModelKey    string `gorm:"primaryKey;size:64"`
	ModelName   string `gorm:"type:text;not null"`
	ChannelName string `gorm:"type:text;not null"`
	Metrics     []byte `gorm:"size:16777216;not null"`
	Scope       uint8  `gorm:"not null;default:0;index:idx_ca_scope_time,priority:1"`
}

const (
	ChannelAnalysisPair uint8 = iota
	ChannelAnalysisAlias
	ChannelAnalysisChannelTotal
	ChannelAnalysisModelTotal
)

// There is one unfinished build per output grain (zero denotes raw logs).
// Its rows have no window entry until the last page commits.
type ChannelAnalysisBuild struct {
	Grain      int64 `gorm:"primaryKey;autoIncrement:false"`
	Start      int64
	End        int64
	Output     int64
	LogCursor  ChannelAnalysisLogCursor       `gorm:"embedded;embeddedPrefix:log_"`
	RowsCursor ChannelAnalysisAggregateCursor `gorm:"embedded;embeddedPrefix:agg_"`
}

type ChannelAnalysisAggregateCursor struct {
	BucketStart int64
	ChannelID   int
	ModelKey    string `gorm:"size:64"`
}

// Attempts whose completion can fall outside a bucket's lookahead are stored
// once, with their interval intact, so they also apply to earlier buckets.
type ChannelAnalysisAttempt struct {
	ID          int64  `gorm:"primaryKey"`
	CompletedAt int64  `gorm:"not null"`
	StartMS     int64  `gorm:"not null"`
	EndMS       int64  `gorm:"not null;index;index:idx_ca_attempt_model,priority:3"`
	ChannelID   int    `gorm:"not null;index:idx_ca_attempt_model,priority:1"`
	ModelKey    string `gorm:"size:64;not null;index:idx_ca_attempt_model,priority:2"`
	ChannelName string `gorm:"type:text;not null"`
	ModelName   string `gorm:"type:text;not null"`
}

// Progress and completed windows are committed together. They are independent
// of log retention and are never rebuilt from the remaining raw logs.
type ChannelAnalysisProgress struct {
	ID                   int `gorm:"primaryKey;autoIncrement:false"`
	AvailableFrom        int64
	ProcessedUntil       int64
	RawLogsAvailableFrom int64 `gorm:"not null;default:0"`
}

func RecordChannelAnalysisLogCleanup(ctx context.Context, before int64) error {
	// Write before the first delete. A partial or interrupted cleanup may
	// already have removed some logs in this range.
	column := clause.Column{Table: clause.CurrentTable, Name: "raw_logs_available_from"}
	return DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"raw_logs_available_from": gorm.Expr("CASE WHEN ? < ? THEN ? ELSE ? END", column, before, before, column),
		}),
	}).Create(&ChannelAnalysisProgress{ID: 1, RawLogsAvailableFrom: before}).Error
}

func GetChannelAnalysisProgress(ctx context.Context) (ChannelAnalysisProgress, error) {
	var progress ChannelAnalysisProgress
	err := channelAnalysisDB(ctx).Where("id = ?", 1).Limit(1).Find(&progress).Error
	return progress, err
}

func LatestChannelAnalysisWindow(ctx context.Context, grain int64) (ChannelAnalysisWindow, error) {
	var window ChannelAnalysisWindow
	err := DB.WithContext(ctx).Where("grain = ? AND retired = ?", grain, false).Order("bucket_start DESC").Limit(1).Find(&window).Error
	return window, err
}

func NextChannelAnalysisWindow(ctx context.Context, grain, from, until int64) (ChannelAnalysisWindow, error) {
	var window ChannelAnalysisWindow
	err := DB.WithContext(ctx).Where("grain = ? AND retired = ? AND bucket_start >= ? AND bucket_end <= ?", grain, false, from, until).
		Order("bucket_start").Limit(1).Find(&window).Error
	return window, err
}

func ListChannelAnalysisWindows(ctx context.Context, from, until, maxGrain int64) ([]ChannelAnalysisWindow, error) {
	var windows []ChannelAnalysisWindow
	err := channelAnalysisDB(ctx).
		Where("bucket_start >= ? AND bucket_start < ? AND bucket_end <= ? AND grain <= ? AND retired = ?", from, until, until, maxGrain, false).
		Order("bucket_start, grain DESC").Find(&windows).Error
	return windows, err
}

func ChannelAnalysisEdgeWindow(ctx context.Context, timestamp int64) (ChannelAnalysisWindow, error) {
	var window ChannelAnalysisWindow
	err := channelAnalysisDB(ctx).
		Where("bucket_start <= ? AND bucket_end > ? AND retired = ?", timestamp, timestamp, false).
		Order("grain, bucket_start DESC").Limit(1).Find(&window).Error
	return window, err
}

type ChannelAnalysisIdentity struct {
	ChannelID   int
	ModelKey    string
	ModelName   string
	ChannelName string
}

func channelAnalysisAggregateQuery(ctx context.Context, windows []ChannelAnalysisWindow, channelID int) *gorm.DB {
	startsByGrain := make(map[int64][]int64, 3)
	for _, window := range windows {
		startsByGrain[window.Grain] = append(startsByGrain[window.Grain], window.BucketStart)
	}
	query := channelAnalysisDB(ctx).Model(&ChannelAnalysisAggregate{})
	buckets := DB.Session(&gorm.Session{NewDB: true})
	for grain, starts := range startsByGrain {
		buckets = buckets.Or("grain = ? AND bucket_start IN ?", grain, starts)
	}
	query = query.Where(buckets)
	if channelID > 0 {
		query = query.Where("channel_id = ?", channelID)
	}
	return query
}

func ListChannelAnalysisIdentities(ctx context.Context, windows []ChannelAnalysisWindow, channelID int) ([]ChannelAnalysisIdentity, error) {
	if len(windows) == 0 {
		return nil, nil
	}
	query := channelAnalysisAggregateQuery(ctx, windows, channelID).Where("channel_id > 0 AND model_key <> ''")
	return listChannelAnalysisIdentities(query, "MAX(bucket_start) DESC")
}

func listChannelAnalysisIdentities(query *gorm.DB, order string) ([]ChannelAnalysisIdentity, error) {
	var identities []ChannelAnalysisIdentity
	// Read each channel/model identity once, with its most recent name first.
	// This lets the caller apply the live model and channel configuration before
	// reading the much larger metrics payloads.
	query = query.
		Select("channel_id, model_key, model_name, channel_name").
		Group("channel_id, model_key, model_name, channel_name").
		Order(order).
		Limit(100001)
	if err := query.Find(&identities).Error; err != nil {
		return nil, err
	}
	if len(identities) > 100000 {
		return nil, ErrChannelAnalysisBudget
	}
	return identities, nil
}

func StreamChannelAnalysisAggregates(ctx context.Context, windows []ChannelAnalysisWindow, channelID int, modelsByChannel map[int][]string, overview, byModel bool, budget *ChannelAnalysisReadBudget, visit func(ChannelAnalysisAggregate) error) error {
	if len(windows) == 0 {
		return nil
	}
	query := channelAnalysisAggregateQuery(ctx, windows, channelID).
		Select("bucket_start", "channel_id", "model_key", "model_name", "channel_name", "metrics")
	if !overview {
		query = query.Where("channel_id > 0 AND model_key <> ''")
	} else if byModel {
		query = query.Where("scope IN ?", []int{int(ChannelAnalysisModelTotal), int(ChannelAnalysisAlias)})
	} else {
		query = query.Where("scope = ?", ChannelAnalysisChannelTotal)
	}
	rowLimit, byteLimit := budget.MaxRows, budget.MaxMetadataBytes
	if rowLimit == 0 {
		rowLimit = 100000
	}
	if byteLimit == 0 {
		byteLimit = 128 << 20
	}
	if budget.RowsRead >= rowLimit || budget.MetadataBytesRead >= byteLimit {
		return ErrChannelAnalysisBudget
	}
	read := func(query *gorm.DB) error {
		rows, err := query.Order("bucket_start DESC").Limit(rowLimit - budget.RowsRead + 1).Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			budget.RowsRead++
			if budget.RowsRead > rowLimit {
				return ErrChannelAnalysisBudget
			}
			var aggregate ChannelAnalysisAggregate
			if err := rows.Scan(&aggregate.BucketStart, &aggregate.ChannelID, &aggregate.ModelKey, &aggregate.ModelName, &aggregate.ChannelName, &aggregate.Metrics); err != nil {
				return err
			}
			budget.MetadataBytesRead += len(aggregate.Metrics)
			if budget.MetadataBytesRead > byteLimit {
				return ErrChannelAnalysisBudget
			}
			if err := visit(aggregate); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	return streamChannelAnalysisModelGroups(query, modelsByChannel, read)
}

func streamChannelAnalysisModelGroups(query *gorm.DB, modelsByChannel map[int][]string, read func(*gorm.DB) error) error {
	if modelsByChannel == nil {
		return read(query)
	}
	type modelGroup struct {
		channel int
		keys    []string
	}
	groups := make([]modelGroup, 0, len(modelsByChannel))
	for channel, keys := range modelsByChannel {
		for len(keys) > 0 {
			n := min(len(keys), 128)
			groups = append(groups, modelGroup{channel, keys[:n]})
			keys = keys[n:]
		}
	}
	for len(groups) > 0 {
		n := min(len(groups), 32)
		filter := DB.Session(&gorm.Session{NewDB: true})
		for _, group := range groups[:n] {
			filter = filter.Or("channel_id = ? AND model_key IN ?", group.channel, group.keys)
		}
		if err := read(query.Session(&gorm.Session{}).Where(filter)); err != nil {
			return err
		}
		groups = groups[n:]
	}
	return nil
}

func channelAnalysisAttemptQuery(ctx context.Context, from, until, availableFrom, processedUntil int64, channelID int) *gorm.DB {
	query := channelAnalysisDB(ctx).Model(&ChannelAnalysisAttempt{}).
		Where("end_ms > ? AND start_ms < ? AND completed_at >= ? AND completed_at < ?", from*1000, until*1000, availableFrom, processedUntil)
	if channelID > 0 {
		query = query.Where("channel_id = ?", channelID)
	}
	return query
}

func ListChannelAnalysisAttemptIdentities(ctx context.Context, from, until, availableFrom, processedUntil int64, channelID int) ([]ChannelAnalysisIdentity, error) {
	return listChannelAnalysisIdentities(channelAnalysisAttemptQuery(ctx, from, until, availableFrom, processedUntil, channelID), "MAX(completed_at) DESC")
}

func ReadChannelAnalysisAttempts(ctx context.Context, from, until, availableFrom, processedUntil int64, channelID int, modelsByChannel map[int][]string) ([]ChannelAnalysisAttempt, error) {
	query := channelAnalysisAttemptQuery(ctx, from, until, availableFrom, processedUntil, channelID).
		Select("start_ms", "end_ms", "channel_id", "channel_name", "model_name")
	const limit = 25000
	var attempts []ChannelAnalysisAttempt
	err := streamChannelAnalysisModelGroups(query, modelsByChannel, func(query *gorm.DB) error {
		rows, err := query.Limit(limit - len(attempts) + 1).Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			if len(attempts) == limit {
				return ErrChannelAnalysisBudget
			}
			var attempt ChannelAnalysisAttempt
			if err := rows.Scan(&attempt.StartMS, &attempt.EndMS, &attempt.ChannelID, &attempt.ChannelName, &attempt.ModelName); err != nil {
				return err
			}
			attempts = append(attempts, attempt)
		}
		return rows.Err()
	})
	return attempts, err
}

func GetChannelAnalysisBuild(ctx context.Context, grain int64) (ChannelAnalysisBuild, error) {
	var build ChannelAnalysisBuild
	err := DB.WithContext(ctx).Where("grain = ?", grain).Limit(1).Find(&build).Error
	return build, err
}

func DiscardChannelAnalysisRawBuild(ctx context.Context, build ChannelAnalysisBuild) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("grain = ? AND bucket_start >= ? AND bucket_start < ?", build.Output, build.Start, build.End).
			Delete(&ChannelAnalysisAggregate{}).Error; err != nil {
			return err
		}
		if err := tx.Where("completed_at >= ? AND completed_at < ?", build.Start, build.End).Delete(&ChannelAnalysisAttempt{}).Error; err != nil {
			return err
		}
		return tx.Where("grain = ?", build.Grain).Delete(&ChannelAnalysisBuild{}).Error
	})
}

func ReadChannelAnalysisAggregatePage(ctx context.Context, windows []ChannelAnalysisWindow, cursor ChannelAnalysisAggregateCursor, budget *ChannelAnalysisReadBudget, visit func(ChannelAnalysisAggregate) error) (ChannelAnalysisAggregateCursor, bool, error) {
	query := channelAnalysisAggregateQuery(ctx, windows, 0)
	if cursor.BucketStart != 0 {
		query = query.Where("bucket_start >= ? AND (bucket_start > ? OR channel_id > ? OR (channel_id = ? AND model_key > ?))",
			cursor.BucketStart, cursor.BucketStart, cursor.ChannelID, cursor.ChannelID, cursor.ModelKey)
	}
	rows, err := query.Order("bucket_start, channel_id, model_key").Limit(budget.MaxRows + 1).Rows()
	if err != nil {
		return cursor, false, err
	}
	defer rows.Close()
	for rows.Next() {
		if budget.RowsRead >= budget.MaxRows {
			return cursor, false, nil
		}
		var row ChannelAnalysisAggregate
		if err := query.ScanRows(rows, &row); err != nil {
			return cursor, false, err
		}
		if budget.RowsRead > 0 && budget.MetadataBytesRead+len(row.Metrics) > budget.MaxMetadataBytes {
			return cursor, false, nil
		}
		budget.RowsRead++
		budget.MetadataBytesRead += len(row.Metrics)
		if err := visit(row); err != nil {
			return cursor, false, err
		}
		cursor = ChannelAnalysisAggregateCursor{BucketStart: row.BucketStart, ChannelID: row.ChannelID, ModelKey: row.ModelKey}
	}
	return cursor, true, rows.Err()
}

func ReadStagedChannelAnalysisRows(ctx context.Context, rows []ChannelAnalysisAggregate) ([]ChannelAnalysisAggregate, error) {
	var staged []ChannelAnalysisAggregate
	for start := 0; start < len(rows); start += 100 {
		keys := make([][]any, 0, 100)
		for _, row := range rows[start:min(start+100, len(rows))] {
			keys = append(keys, []any{row.Grain, row.BucketStart, row.ChannelID, row.ModelKey})
		}
		var page []ChannelAnalysisAggregate
		if err := DB.WithContext(ctx).Where("(grain, bucket_start, channel_id, model_key) IN ?", keys).Find(&page).Error; err != nil {
			return nil, err
		}
		staged = append(staged, page...)
	}
	return staged, nil
}

func SaveChannelAnalysisWindows(ctx context.Context, windows []ChannelAnalysisWindow, rows []ChannelAnalysisAggregate, attempts []ChannelAnalysisAttempt, progress *ChannelAnalysisProgress) error {
	return saveChannelAnalysisPage(ctx, windows, rows, attempts, progress, nil)
}

func SaveChannelAnalysisPage(ctx context.Context, windows []ChannelAnalysisWindow, rows []ChannelAnalysisAggregate, attempts []ChannelAnalysisAttempt, progress *ChannelAnalysisProgress, build *ChannelAnalysisBuild) error {
	return saveChannelAnalysisPage(ctx, windows, rows, attempts, progress, build)
}

func saveChannelAnalysisPage(ctx context.Context, windows []ChannelAnalysisWindow, rows []ChannelAnalysisAggregate, attempts []ChannelAnalysisAttempt, progress *ChannelAnalysisProgress, build *ChannelAnalysisBuild) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if len(windows) > 0 {
			if err := tx.Create(&windows).Error; err != nil {
				return err
			}
		}
		if len(rows) > 0 {
			writer := tx
			if build != nil {
				writer = tx.Clauses(clause.OnConflict{
					Columns:   []clause.Column{{Name: "grain"}, {Name: "bucket_start"}, {Name: "channel_id"}, {Name: "model_key"}},
					DoUpdates: clause.AssignmentColumns([]string{"metrics", "channel_name"}),
				})
			}
			if err := writer.CreateInBatches(&rows, 100).Error; err != nil {
				return err
			}
		}
		if build != nil {
			if len(windows) == 0 {
				if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(build).Error; err != nil {
					return err
				}
			} else if err := tx.Where("grain = ?", build.Grain).Delete(&ChannelAnalysisBuild{}).Error; err != nil {
				return err
			}
		}
		if len(attempts) > 0 {
			if err := tx.CreateInBatches(&attempts, 100).Error; err != nil {
				return err
			}
		}
		if progress == nil {
			return nil
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{"available_from", "processed_until"}),
		}).Create(progress).Error
	})
}

func PruneChannelAnalysisWindows(ctx context.Context, grain, until int64) error {
	query := DB.WithContext(ctx).Model(&ChannelAnalysisWindow{}).
		Where("grain = ? AND bucket_start < ? AND bucket_end <= ?", grain, until, until)
	var starts []int64
	if err := query.Order("bucket_start").Limit(288).Pluck("bucket_start", &starts).Error; err != nil || len(starts) == 0 {
		return err
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		type aggregateKey struct {
			BucketStart int64
			ChannelID   int
			ModelKey    string
		}
		const limit = 1000
		var keys []aggregateKey
		if err := tx.Model(&ChannelAnalysisAggregate{}).Select("bucket_start", "channel_id", "model_key").
			Where("grain = ? AND bucket_start IN ?", grain, starts).
			Order("bucket_start, channel_id, model_key").Limit(limit).Find(&keys).Error; err != nil {
			return err
		}
		if len(keys) != 0 {
			last := keys[len(keys)-1]
			if err := tx.Where("grain = ? AND bucket_start IN ?", grain, starts).
				Where("(bucket_start < ?) OR (bucket_start = ? AND (channel_id < ? OR (channel_id = ? AND model_key <= ?)))",
					last.BucketStart, last.BucketStart, last.ChannelID, last.ChannelID, last.ModelKey).
				Delete(&ChannelAnalysisAggregate{}).Error; err != nil {
				return err
			}
			if len(keys) == limit {
				// Hide the partial bucket until its remaining rows are pruned.
				if err := tx.Model(&ChannelAnalysisWindow{}).Where("grain = ? AND bucket_start = ?", grain, last.BucketStart).
					Update("retired", true).Error; err != nil {
					return err
				}
				starts = starts[:sort.Search(len(starts), func(i int) bool { return starts[i] >= last.BucketStart })]
			}
		}
		if len(starts) == 0 {
			return nil
		}
		return tx.Where("grain = ? AND bucket_start IN ?", grain, starts).Delete(&ChannelAnalysisWindow{}).Error
	})
}
