package model

import (
	"context"
	"errors"
)

const (
	channelAnalysisRowLimit      = 25000
	channelAnalysisMetadataLimit = 32 << 20
)

var ErrChannelAnalysisBudget = errors.New("channel analysis read budget exceeded")

// Configuration comes from the main database, which need not host the logs.
func GetChannelAnalysisConfig(ctx context.Context) ([]Channel, []string, error) {
	var channels []Channel
	if err := DB.WithContext(ctx).Select("id", "name", "status", "models").Find(&channels).Error; err != nil {
		return nil, nil, err
	}
	var modelNames []string
	err := DB.WithContext(ctx).Model(&Model{}).Where("name_rule = ?", NameRuleExact).Pluck("model_name", &modelNames).Error
	return channels, modelNames, err
}

func StreamChannelAnalysis(ctx context.Context, filter LogFilter, readUntil int64, channelIDs []int, visit func(*Log)) error {
	query := LOG_DB.WithContext(ctx).Model(&Log{}).
		Select("created_at", "channel_id", "model_name", "type", "prompt_tokens", "completion_tokens", "is_stream", "use_time", "other").
		Where("created_at >= ? AND created_at <= ?", filter.StartTimestamp, readUntil).
		Where("channel_id > 0 AND type IN ?", []int{LogTypeConsume, LogTypeError}).
		Where("NOT (token_id = 0 AND token_name = ?)", "Model test").
		Limit(channelAnalysisRowLimit + 1)
	if filter.Channel > 0 {
		query = query.Where("channel_id = ?", filter.Channel)
	}
	if len(channelIDs) > 0 {
		query = query.Where("channel_id IN ?", channelIDs)
	}
	rows, err := query.Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	metadataBytes := 0
	for n := 0; rows.Next(); n++ {
		if n == channelAnalysisRowLimit {
			return ErrChannelAnalysisBudget
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var log Log
		if err := LOG_DB.ScanRows(rows, &log); err != nil {
			return err
		}
		metadataBytes += len(log.Other)
		if metadataBytes > channelAnalysisMetadataLimit {
			return ErrChannelAnalysisBudget
		}
		visit(&log)
	}
	return rows.Err()
}
