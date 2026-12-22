package model

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	channelAnalysisRowLimit      = 25000
	channelAnalysisMetadataLimit = 32 << 20
)

var ErrChannelAnalysisBudget = errors.New("channel analysis read budget exceeded")

type ChannelAnalysisReadBudget struct {
	MaxRows, MaxMetadataBytes   int
	RowsRead, MetadataBytesRead int
}

type channelAnalysisSnapshotKey struct{}

func channelAnalysisDB(ctx context.Context) *gorm.DB {
	if db, ok := ctx.Value(channelAnalysisSnapshotKey{}).(*gorm.DB); ok {
		return db.WithContext(ctx)
	}
	return DB.WithContext(ctx)
}

func WithChannelAnalysisSnapshot(ctx context.Context, read func(context.Context) error) error {
	options := sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		// The SQLite driver uses deferred BEGIN when ReadOnly is set,
		// even with _txlock=immediate configured for gateway writers.
		options.Isolation = sql.LevelDefault
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return read(context.WithValue(ctx, channelAnalysisSnapshotKey{}, tx))
	}, &options)
}

func ChannelAnalysisUsesSeparateLogs() bool { return DB != LOG_DB }

func channelAnalysisLogDB(ctx context.Context) *gorm.DB {
	if ChannelAnalysisUsesSeparateLogs() {
		return LOG_DB.WithContext(ctx)
	}
	return channelAnalysisDB(ctx)
}

// Configuration comes from the main database, which need not host the logs.
func GetChannelAnalysisConfig(ctx context.Context) ([]Channel, []string, error) {
	var channels []Channel
	if err := channelAnalysisDB(ctx).Select("id", "name", "status", "models").Find(&channels).Error; err != nil {
		return nil, nil, err
	}
	var modelNames []string
	err := channelAnalysisDB(ctx).Model(&Model{}).Where("name_rule = ?", NameRuleExact).Pluck("model_name", &modelNames).Error
	return channels, modelNames, err
}

func EarliestChannelAnalysisLog(ctx context.Context) (int64, error) {
	var timestamps []int64
	err := channelAnalysisLogDB(ctx).Model(&Log{}).
		Where("created_at > 0").Order("created_at").Limit(1).Pluck("created_at", &timestamps).Error
	if len(timestamps) == 0 {
		return 0, err
	}
	return timestamps[0], err
}

func ChannelAnalysisLogTTLBoundary(now time.Time) int64 {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		if days := clickHouseLogTTLDays(); days > 0 {
			return now.Unix() - int64(days)*86400
		}
	}
	return 0
}

type ChannelAnalysisLogCursor struct {
	CreatedAt       int64
	LogID           int
	TimestampOffset int
}

func channelAnalysisLogs(ctx context.Context, from, readUntil int64, channelID int, channelIDs []int) *gorm.DB {
	query := channelAnalysisLogDB(ctx).Model(&Log{}).
		Select(`id, created_at, channel_id, model_name, type, quota, prompt_tokens, completion_tokens, is_stream, use_time, other`).
		Where("created_at >= ? AND created_at < ?", from, readUntil).
		Where("channel_id > 0 AND type IN ?", []int{LogTypeConsume, LogTypeError, LogTypeRefund}).
		Where("NOT (token_id = 0 AND token_name = ?)", "Model test")
	if channelID > 0 {
		query = query.Where("channel_id = ?", channelID)
	}
	if len(channelIDs) > 0 {
		query = query.Where("channel_id IN ?", channelIDs)
	}
	return query
}

func StreamChannelAnalysis(ctx context.Context, from, readUntil int64, channelID int, channelIDs []int, budget *ChannelAnalysisReadBudget, modelHint string, match func(*Log) bool, visit func(*Log)) error {
	maxRows, maxMetadata := budget.MaxRows, budget.MaxMetadataBytes
	if maxRows == 0 {
		maxRows = channelAnalysisRowLimit
	}
	if maxMetadata == 0 {
		maxMetadata = channelAnalysisMetadataLimit
	}
	if budget.RowsRead > maxRows || budget.MetadataBytesRead > maxMetadata {
		return ErrChannelAnalysisBudget
	}
	query := channelAnalysisLogs(ctx, from, readUntil, channelID, channelIDs)
	if modelHint != "" {
		// All supported alias normalizations preserve this part of the name.
		// Escaped JSON is evaluated in Go to cover historical encodings.
		pattern := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(modelHint) + "%"
		if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
			query = query.Where("position(model_name, ?) > 0 OR position(other, ?) > 0 OR position(other, ?) > 0",
				modelHint, modelHint, `\`)
		} else {
			query = query.Where("model_name LIKE ? ESCAPE '!' OR other LIKE ? ESCAPE '!' OR other LIKE ? ESCAPE '!'",
				pattern, pattern, `%\%`)
		}
	}
	limit := maxRows - budget.RowsRead
	if match != nil {
		// Separate the candidate scan from the matching-row budget. Requested
		// model names and channel-specific aliases are resolved in Go, including
		// historical metadata that is not guaranteed to contain valid JSON.
		limit = max(100000, limit)
	}
	rows, err := query.Limit(limit + 1).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	var scannedBytes int
	for scanned := 0; rows.Next(); scanned++ {
		if scanned >= limit {
			return ErrChannelAnalysisBudget
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var log Log
		if err := scanAnalysisLog(rows, &log); err != nil {
			return err
		}
		size := len(log.Other) + len(log.ModelName)
		scannedBytes += size
		if scannedBytes > max(128<<20, maxMetadata) {
			return ErrChannelAnalysisBudget
		}
		if match != nil && !match(&log) {
			continue
		}
		budget.RowsRead++
		budget.MetadataBytesRead += size
		if budget.RowsRead > maxRows || budget.MetadataBytesRead > maxMetadata {
			return ErrChannelAnalysisBudget
		}
		visit(&log)
	}
	return rows.Err()
}

func ReadChannelAnalysisLogPage(ctx context.Context, from, until int64, cursor ChannelAnalysisLogCursor, budget *ChannelAnalysisReadBudget, visit func(*Log)) (ChannelAnalysisLogCursor, bool, error) {
	query := channelAnalysisLogs(ctx, from, until, 0, nil)
	clickhouse := common.UsingLogDatabase(common.DatabaseTypeClickHouse)
	if clickhouse {
		// Older ClickHouse logs have id=0 and request IDs can repeat on
		// retries. Rows that tie on every projected value are interchangeable.
		query = query.Where("created_at >= ?", cursor.CreatedAt).
			Order("created_at, request_id, id, channel_id, type, model_name, quota, prompt_tokens, completion_tokens, is_stream, use_time, other").
			Offset(cursor.TimestampOffset)
	} else if cursor.CreatedAt != 0 {
		query = query.Where("created_at >= ? AND (created_at > ? OR id > ?)", cursor.CreatedAt, cursor.CreatedAt, cursor.LogID)
	}
	if !clickhouse {
		query = query.Order("created_at, id")
	}
	rows, err := query.Limit(budget.MaxRows + 1).Rows()
	if err != nil {
		return cursor, false, err
	}
	defer rows.Close()
	for rows.Next() {
		if budget.RowsRead >= budget.MaxRows {
			return cursor, false, nil
		}
		var log Log
		if err := scanAnalysisLog(rows, &log); err != nil {
			return cursor, false, err
		}
		size := len(log.Other) + len(log.ModelName)
		// Always consume a first row, even when one record alone exceeds
		// the configured page size. Otherwise the cursor could never advance.
		if budget.RowsRead > 0 && budget.MetadataBytesRead+size > budget.MaxMetadataBytes {
			return cursor, false, nil
		}
		budget.RowsRead++
		budget.MetadataBytesRead += size
		visit(&log)
		if cursor.CreatedAt != log.CreatedAt {
			cursor.TimestampOffset = 0
		}
		cursor.CreatedAt, cursor.LogID = log.CreatedAt, log.Id
		cursor.TimestampOffset++
	}
	return cursor, true, rows.Err()
}

func scanAnalysisLog(rows *sql.Rows, log *Log) error {
	var name, other sql.NullString
	var quota, prompt, completion, duration sql.Null[int]
	var stream sql.NullBool
	err := rows.Scan(&log.Id, &log.CreatedAt, &log.ChannelId, &name, &log.Type, &quota, &prompt, &completion, &stream, &duration, &other)
	log.ModelName, log.Other = name.String, other.String
	log.Quota, log.PromptTokens, log.CompletionTokens = quota.V, prompt.V, completion.V
	log.IsStream, log.UseTime = stream.Bool, duration.V
	return err
}
