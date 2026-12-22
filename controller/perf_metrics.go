package controller

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

func usablePerfMetricGroups(c *gin.Context) []string {
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	usableGroups := service.GetUserUsableGroups(userGroup)
	// A non-nil empty list restricts the metrics query to zero groups.
	groups := make([]string, 0, len(usableGroups))
	for group := range usableGroups {
		if group == "auto" || ratio_setting.ContainsGroupRatio(group) {
			groups = append(groups, group)
		}
	}
	return groups
}

const (
	channelAnalysisTimeout          = 3 * time.Second
	channelAnalysisLookaheadSeconds = 5 * 60
)

var channelAnalysisSlot = make(chan struct{}, 1)

func GetChannelAnalysis(c *gin.Context) {
	var params struct {
		Start            int64    `form:"start_timestamp" binding:"required,gt=0"`
		End              int64    `form:"end_timestamp" binding:"required,gtfield=Start"`
		View             string   `form:"view,default=channel" binding:"oneof=channel model"`
		Channel          int      `form:"channel" binding:"min=0"`
		Keyword          string   `form:"keyword" binding:"max=128"`
		Model            string   `form:"model_name" binding:"max=255"`
		ModelRule        *int     `form:"model_rule" binding:"omitempty,oneof=0 1 2 3"`
		Details          bool     `form:"details"`
		DetailModel      *string  `form:"detail_model" binding:"omitempty,max=255"`
		SuccessRateBelow *float64 `form:"success_rate_below" binding:"omitempty,min=0,max=100"`
		TTFTP95Above     *float64 `form:"ttft_p95_above" binding:"omitempty,gte=0"`
	}
	if err := c.ShouldBindQuery(&params); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	now := common.GetTimestamp()
	params.End = min(params.End, now)
	params.Model = strings.TrimSpace(params.Model)
	byModel := params.View == "model"
	if params.End <= params.Start || (params.ModelRule != nil && params.Model == "") ||
		(params.DetailModel != nil && (!byModel || params.Model != "")) ||
		(!byModel && (params.SuccessRateBelow != nil || params.TTFTP95Above != nil)) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if params.End-params.Start > 31*24*3600 {
		common.ApiError(c, common.NewMessage("The time range cannot exceed {{days}} days", map[string]any{"days": 31}))
		return
	}
	select {
	case channelAnalysisSlot <- struct{}{}:
		defer func() { <-channelAnalysisSlot }()
	default:
		common.ApiErrorStatus(c, http.StatusTooManyRequests, common.NewMessage("Channel analysis is busy. Try again shortly."))
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), channelAnalysisTimeout)
	defer cancel()
	readUntil := min(now, params.End+channelAnalysisLookaheadSeconds)
	errorLogs, consumeLogs := constant.ErrorLogEnabled, common.LogConsumeEnabled
	if !errorLogs || !consumeLogs {
		params.SuccessRateBelow = nil
	}
	rows, coverage, err := perfmetrics.QueryChannelAnalysis(ctx, perfmetrics.ChannelAnalysisQuery{
		LogFilter: model.LogFilter{
			StartTimestamp: params.Start, EndTimestamp: params.End,
			Channel: params.Channel, ModelName: params.Model,
		},
		Keyword: strings.TrimSpace(params.Keyword), ModelRule: params.ModelRule, ByModel: byModel,
		Details: params.Details, DetailModel: params.DetailModel,
		SuccessRateBelow: params.SuccessRateBelow, TTFTP95Above: params.TTFTP95Above,
		ReadUntil: readUntil, ReportSuccessRate: errorLogs && consumeLogs,
	})
	switch {
	case c.Request.Context().Err() != nil:
		return
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, model.ErrChannelAnalysisBudget):
		common.ApiErrorStatus(c, http.StatusUnprocessableEntity, common.NewMessage("Channel analysis exceeded its query budget. Choose a shorter time range or a specific channel."))
		return
	case err != nil:
		common.SysError(common.LogText("channel analysis query failed: %s", err.Error()))
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Database error, please contact the administrator"))
		return
	}
	common.ApiSuccess(c, gin.H{
		"rows": rows, "start_timestamp": params.Start, "end_timestamp": params.End,
		"error_logs": errorLogs, "consume_logs": consumeLogs, "concurrency_observed_until": readUntil,
		"coverage": coverage,
	})
}

func GetPerfMetricsSummary(c *gin.Context) {
	getPerfMetricsSummary(c, usablePerfMetricGroups(c))
}

func GetDashboardPerfMetricsSummary(c *gin.Context) {
	getPerfMetricsSummary(c, append(lo.Keys(ratio_setting.GetGroupRatioCopy()), "auto"))
}

func getPerfMetricsSummary(c *gin.Context, groups []string) {
	hours := 24
	if rawHours := c.Query("hours"); rawHours != "" {
		if parsed, err := strconv.Atoi(rawHours); err == nil {
			hours = parsed
		}
	}

	recentModels := c.QueryArray("recent_model")
	if len(recentModels) > perfmetrics.MaxRecentModels {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	result, err := perfmetrics.QuerySummaryAll(hours, groups, recentModels...)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    result,
	})
}

func GetPerfMetrics(c *gin.Context) {
	modelName := c.Query("model")
	if modelName == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "model is required",
		})
		return
	}

	hours := 24
	if rawHours := c.Query("hours"); rawHours != "" {
		if parsed, err := strconv.Atoi(rawHours); err == nil {
			hours = parsed
		}
	}

	result, err := perfmetrics.Query(perfmetrics.QueryParams{
		Model:         modelName,
		Group:         c.Query("group"),
		Hours:         hours,
		AllowedGroups: usablePerfMetricGroups(c),
	})
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    result,
	})
}
