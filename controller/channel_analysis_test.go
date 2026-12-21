package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelAnalysis(t *testing.T) {
	previousErrorLogs := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = previousErrorLogs })
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Model{}, &model.Log{}))
	require.NoError(t, db.Create(&model.Channel{Id: 8, Name: "primary", Models: "a,b"}).Error)
	logs := []model.Log{
		{ChannelId: 8, ModelName: "a", RequestId: "retry", Type: model.LogTypeError, Other: `{"status_code":429}`},
		{ChannelId: 9, ModelName: "a", RequestId: "retry", Type: model.LogTypeConsume, UseTime: 10, IsStream: true, Other: `{"frt":5000,"admin_info":{"use_channel":["8","9"]}}`},
		{ChannelId: 8, ModelName: "a", Type: model.LogTypeConsume, PromptTokens: 100, CompletionTokens: 11, IsStream: true, Other: `{"cache_tokens":10,"admin_info":{"attempt_start_ms":100000,"attempt_end_ms":102000,"attempt_ttft_ms":1000}}`},
		{ChannelId: 8, ModelName: "b", Type: model.LogTypeConsume, PromptTokens: 300, CompletionTokens: 1, IsStream: true, Other: `{"cache_tokens":0,"admin_info":{"attempt_start_ms":101000,"attempt_end_ms":105000,"attempt_ttft_ms":500}}`},
		{ChannelId: 8, ModelName: "b", Type: model.LogTypeError, Other: `{"status_code":400,"admin_info":{"attempt_start_ms":102000,"attempt_end_ms":103000}}`},
		{ChannelId: 8, ModelName: "a", Type: model.LogTypeConsume, Other: `{"stream_status":{"status":"error","end_reason":"client_gone"}}`},
		{ChannelId: 8, ModelName: "a", Type: model.LogTypeConsume, Other: `{"stream_status":{"status":"error","end_reason":"timeout"}}`},
		{ChannelId: 8, ModelName: "a", Type: model.LogTypeConsume, TokenName: "Model test"},
		{ChannelId: 8, ModelName: "a", Type: model.LogTypeConsume, Other: `{"violation_fee":true}`},
		{ChannelId: 8, ModelName: "a", Type: model.LogTypeConsume, Other: `{"is_task":true,"task_id":"task-adjusted","pre_consumed_quota":0,"actual_quota":10}`},
		{ChannelId: 8, ModelName: "a", Type: model.LogTypeRefund},
		{ChannelId: 9, ModelName: "c", Type: model.LogTypeError, Other: `{"status_code":422}`},
	}
	for i := range logs {
		logs[i].CreatedAt = 105
	}
	require.NoError(t, db.Create(&logs).Error)
	const period = "start_timestamp=100&end_timestamp=159"
	t.Run("channel counts only eligible attempts and combines observations", func(t *testing.T) {
		resp := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, period+"&channel=8")[0]
		require.Equal(t, true, resp["success"], resp)
		rows := resp["data"].(map[string]any)["rows"].([]any)
		require.Len(t, rows, 1)
		row := rows[0].(map[string]any)
		assert.EqualValues(t, 6, row["total"])
		assert.EqualValues(t, 2, row["success"])
		assert.EqualValues(t, 2, row["failure"])
		assert.EqualValues(t, 1, row["client_errors"])
		assert.EqualValues(t, 1, row["cancelled"])
		assert.EqualValues(t, 1, row["interrupted"])
		assert.EqualValues(t, 50, row["success_rate"])
		assert.EqualValues(t, 50, row["cache_hit_rate"])
		assert.Equal(t, []any{200.0, 290.0, 298.0}, row["input"])
		assert.Equal(t, []any{100.0, 100.0, 100.0}, row["tpot_ms"])
		assert.Equal(t, []any{10.0, 10.0, 10.0}, row["tps"])
		assert.EqualValues(t, 750, row["ttft_ms"].([]any)[0])
		assert.EqualValues(t, 3000, row["e2e_ms"].([]any)[0])
		assert.EqualValues(t, 2, row["peak"])
		assert.InDelta(t, 0.11667, row["average"], 0.00001)
		assert.EqualValues(t, 6, row["rpm"])
		assert.Len(t, row["children"], 2)
	})
	t.Run("model view preserves deleted channels and excludes retry-wide latency", func(t *testing.T) {
		resp := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, period+"&view=model")[0]
		rows := resp["data"].(map[string]any)["rows"].([]any)
		require.Len(t, rows, 3)
		row := rows[0].(map[string]any)
		assert.Equal(t, "a", row["name"])
		assert.EqualValues(t, 5, row["total"])
		children := row["children"].([]any)
		require.Len(t, children, 2)
		deleted := children[1].(map[string]any)
		assert.EqualValues(t, 9, deleted["channel_id"])
		assert.Nil(t, deleted["ttft_ms"])
		assert.Nil(t, deleted["e2e_ms"])
		assert.Nil(t, deleted["peak"])
		assert.Nil(t, rows[2].(map[string]any)["success_rate"])
	})
	t.Run("empty and invalid filters", func(t *testing.T) {
		resp := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, period+"&keyword=unknown")[0]
		assert.Empty(t, resp["data"].(map[string]any)["rows"])
		for _, q := range []string{"", period + "&channel=-1", period + "&view=unknown", period + "&model_name=a&model_rule=4", period + "&model_rule=0", "start_timestamp=2&end_timestamp=1", "start_timestamp=1&end_timestamp=4000000"} {
			assert.Equal(t, false, callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, q)[0]["success"], q)
		}
	})
	t.Run("a single character matches an exact model", func(t *testing.T) {
		resp := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, period+"&model_name=b")[0]
		require.Equal(t, true, resp["success"], resp)
		rows := resp["data"].(map[string]any)["rows"].([]any)
		require.Len(t, rows, 1)
		assert.EqualValues(t, 2, rows[0].(map[string]any)["total"])
	})
	t.Run("partial logs do not report a success rate", func(t *testing.T) {
		constant.ErrorLogEnabled = false
		t.Cleanup(func() { constant.ErrorLogEnabled = true })
		resp := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, period+"&channel=8")[0]
		require.Equal(t, true, resp["success"], resp)
		data := resp["data"].(map[string]any)
		assert.Equal(t, false, data["error_logs"])
		row := data["rows"].([]any)[0].(map[string]any)
		assert.EqualValues(t, 6, row["total"])
		assert.Nil(t, row["success_rate"])
		for _, child := range row["children"].([]any) {
			assert.Nil(t, child.(map[string]any)["success_rate"])
		}
	})
	t.Run("attempts logged after the selected end contribute only to concurrency", func(t *testing.T) {
		require.NoError(t, db.Create(&[]model.Log{
			{CreatedAt: 206, Type: model.LogTypeConsume, ChannelId: 8, ModelName: "a", Other: `{"admin_info":{"attempt_start_ms":201000,"attempt_end_ms":206000}}`},
			{CreatedAt: 211, Type: model.LogTypeConsume, ChannelId: 8, ModelName: "a", Other: `{"admin_info":{"attempt_start_ms":202000,"attempt_end_ms":211000}}`},
			{CreatedAt: 213, Type: model.LogTypeConsume, ChannelId: 8, ModelName: "b", Other: `{"admin_info":{"attempt_start_ms":210000,"attempt_end_ms":213000}}`},
		}).Error)
		resp := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, "start_timestamp=200&end_timestamp=209&channel=8")[0]
		require.Equal(t, true, resp["success"], resp)
		row := resp["data"].(map[string]any)["rows"].([]any)[0].(map[string]any)
		assert.EqualValues(t, 1, row["total"])
		assert.EqualValues(t, 2, row["timed_attempts"])
		assert.EqualValues(t, 2, row["peak"])
		assert.InDelta(t, 1.3, row["average"], 0.00001)
	})
}

func TestChannelAnalysisUsesRelayLogOutcomes(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Model{}, &model.Log{}, &model.User{}))
	previousConsume, previousError, previousBatch := common.LogConsumeEnabled, constant.ErrorLogEnabled, common.BatchUpdateEnabled
	common.LogConsumeEnabled, constant.ErrorLogEnabled, common.BatchUpdateEnabled = true, true, false
	t.Cleanup(func() {
		common.LogConsumeEnabled, constant.ErrorLogEnabled, common.BatchUpdateEnabled = previousConsume, previousError, previousBatch
	})
	channel := &model.Channel{Id: 11, Name: "primary", Models: "video,stream"}
	require.NoError(t, db.Create(channel).Error)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	c.Set("original_model", "video")
	info := &relaycommon.RelayInfo{
		OriginModelName: "video",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: channel.Id},
		TaskRelayInfo:   &relaycommon.TaskRelayInfo{Action: "submit"},
	}
	start := common.GetTimestamp() - 1
	service.RequestPolicy(c).BeginAttempt(channel, "default")
	service.LogTaskConsumption(c, info, &model.Task{TaskID: "accepted"})
	service.RequestPolicy(c).BeginAttempt(channel, "default")
	err := taskSubmissionAPIError(&dto.TaskError{Message: "upstream failure", StatusCode: http.StatusBadGateway})
	service.RecordRelayErrorLog(c, channel.Id, err, info)

	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info.OriginModelName, info.IsStream = "stream", true
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.MarkIncomplete("content_filter")
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	service.RequestPolicy(c).BeginAttempt(channel, "default")
	other := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 0, 0, 1)
	model.RecordConsumeLog(c, 0, model.RecordConsumeLogParams{ChannelId: channel.Id, ModelName: "stream", IsStream: true, Other: other})
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.RequireTerminal()
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	service.RequestPolicy(c).BeginAttempt(channel, "default")
	other = service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 0, 0, 1)
	model.RecordConsumeLog(c, 0, model.RecordConsumeLogParams{ChannelId: channel.Id, ModelName: "stream", IsStream: true, Other: other})
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	info.StreamStatus.MarkNoEvent("", 0)
	service.RequestPolicy(c).BeginAttempt(channel, "default")
	other = service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 0, 0, 1)
	model.RecordConsumeLog(c, 0, model.RecordConsumeLogParams{ChannelId: channel.Id, ModelName: "stream", IsStream: true, Other: other})

	query := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d&channel=11&view=model", start, common.GetTimestamp())
	resp := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, query)[0]
	require.Equal(t, true, resp["success"], resp)
	rows := resp["data"].(map[string]any)["rows"].([]any)
	require.Len(t, rows, 2)
	stream, video := rows[0].(map[string]any), rows[1].(map[string]any)
	assert.Equal(t, "stream", stream["name"])
	assert.EqualValues(t, 1, stream["client_errors"])
	assert.EqualValues(t, 2, stream["interrupted"])
	assert.EqualValues(t, 0, stream["success_rate"])
	assert.Equal(t, "video", video["name"])
	assert.EqualValues(t, 2, video["total"])
	assert.EqualValues(t, 50, video["success_rate"])
}

func TestChannelAnalysisRejectsOverBudgetReads(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Model{}, &model.Log{}))
	logs := make([]model.Log, 25001)
	for i := range logs {
		logs[i] = model.Log{ChannelId: 1, ModelName: "busy-model", CreatedAt: 105, Type: model.LogTypeConsume}
	}
	require.NoError(t, db.CreateInBatches(logs, 200).Error)
	require.NoError(t, db.Create(&model.Log{ChannelId: 2, ModelName: "quiet-model", CreatedAt: 105, Type: model.LogTypeConsume}).Error)

	const url = "/api/channel/analysis?start_timestamp=100&end_timestamp=109"
	response := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(http.MethodGet, url, nil)
	GetChannelAnalysis(c)
	assert.Equal(t, http.StatusUnprocessableEntity, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "Choose a shorter time range or a specific channel")
	assert.NotContains(t, response.Body.String(), `"rows"`)

	response = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(http.MethodGet, url+"&channel=2", nil)
	GetChannelAnalysis(c)
	assert.Equal(t, http.StatusOK, response.Code)
	assert.Contains(t, response.Body.String(), `"total":1`)
	assert.NotContains(t, response.Body.String(), "busy-model")
}

func TestChannelAnalysisUsesCurrentConfiguration(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	logDB, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, logDB, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Model{}))
	require.NoError(t, logDB.AutoMigrate(&model.Log{}))
	require.NoError(t, db.Create(&[]model.Channel{
		{Id: 1, Name: "primary", Models: "qwen3-max, qwen3-max ,, on-2026,off-2026-preview,deepseek-v4-pro"},
		{Id: 2, Name: "paused", Models: "qwen3-max, backup-2026,deepseek-v4-pro,deepseek-v4-pro-low", Status: common.ChannelStatusManuallyDisabled},
		{Id: 3, Name: "empty"},
	}).Error)
	require.NoError(t, db.Create(&model.Model{ModelName: "metadata-only"}).Error)
	require.NoError(t, logDB.Create(&[]model.Log{
		{ChannelId: 1, CreatedAt: 105, Type: model.LogTypeConsume, ModelName: "qwen-priced", Other: `{"admin_info":{"requested_model":"qwen3-max"},"response_model":{"requested_model":"different"}}`},
		{ChannelId: 1, CreatedAt: 105, Type: model.LogTypeConsume, ModelName: "qwen-priced", Other: `{"response_model":{"requested_model":"qwen3-max"}}`},
		{ChannelId: 1, CreatedAt: 105, Type: model.LogTypeError, ModelName: "qwen3-max", Other: `{"status_code":429}`},
		{ChannelId: 1, CreatedAt: 105, Type: model.LogTypeConsume, ModelName: "deepseek-v4-pro"},
		{ChannelId: 1, CreatedAt: 105, Type: model.LogTypeError, ModelName: "deepseek-v4-pro-low", Other: `{"status_code":429}`},
		{ChannelId: 1, CreatedAt: 105, Type: model.LogTypeConsume, ModelName: "removed-model"},
		{ChannelId: 2, CreatedAt: 105, Type: model.LogTypeConsume, ModelName: "deepseek-v4-pro-low"},
		{ChannelId: 4, CreatedAt: 105, Type: model.LogTypeConsume, ModelName: "qwen3-max"},
	}).Error)

	const period = "start_timestamp=100&end_timestamp=159"
	rowsFor := func(t *testing.T, search string) []any {
		t.Helper()
		resp := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, period+search)[0]
		require.Equal(t, true, resp["success"], resp)
		return resp["data"].(map[string]any)["rows"].([]any)
	}
	t.Run("exact model includes disabled and deleted channels and counts the requested name", func(t *testing.T) {
		rows := rowsFor(t, "&view=model&model_name=qwen3-max&model_rule=0")
		require.Len(t, rows, 1)
		row := rows[0].(map[string]any)
		assert.Equal(t, "qwen3-max", row["name"])
		assert.Equal(t, true, row["model_managed"])
		children := row["children"].([]any)
		require.Len(t, children, 3)
		active, deleted, paused := children[0].(map[string]any), children[1].(map[string]any), children[2].(map[string]any)
		assert.EqualValues(t, 2, active["success"])
		assert.EqualValues(t, 1, active["failure"])
		assert.EqualValues(t, common.ChannelStatusManuallyDisabled, paused["channel_status"])
		assert.EqualValues(t, 0, paused["total"])
		assert.Nil(t, paused["success_rate"])
		assert.EqualValues(t, 4, deleted["channel_id"])
		assert.Nil(t, deleted["channel_status"])
		assert.Equal(t, true, deleted["historical"])
	})
	t.Run("removed bindings keep metrics while empty channels remain visible", func(t *testing.T) {
		rows := rowsFor(t, "")
		require.Len(t, rows, 4)
		primary, empty := rows[0].(map[string]any), rows[3].(map[string]any)
		assert.Equal(t, "empty", empty["name"])
		assert.EqualValues(t, 0, empty["total"])
		assert.Empty(t, empty["children"])
		children := primary["children"].([]any)
		require.Len(t, children, 5)
		removed := children[2].(map[string]any)
		assert.Equal(t, "removed-model", removed["name"])
		assert.Equal(t, true, removed["historical"])
		assert.EqualValues(t, 1, removed["total"])
	})
	t.Run("routing fallback joins aliases only when the channel has no exact configured name", func(t *testing.T) {
		rows := rowsFor(t, "&view=model&model_name=DEEPSEEK")
		require.Len(t, rows, 2)
		base, exact := rows[0].(map[string]any), rows[1].(map[string]any)
		assert.Equal(t, "deepseek-v4-pro", base["name"])
		assert.EqualValues(t, 1, base["success"])
		assert.EqualValues(t, 1, base["failure"])
		assert.Equal(t, "deepseek-v4-pro-low", exact["name"])
		assert.EqualValues(t, 1, exact["success"])
		assert.EqualValues(t, 0, exact["failure"])
	})
	t.Run("metadata-only exact models have no channel samples", func(t *testing.T) {
		rows := rowsFor(t, "&view=model&model_name=metadata-only&model_rule=0")
		require.Len(t, rows, 1)
		row := rows[0].(map[string]any)
		assert.Equal(t, true, row["model_managed"])
		assert.EqualValues(t, 0, row["total"])
		assert.Empty(t, row["children"])
	})
	t.Run("model management suffix filters follow the catalog matching rule", func(t *testing.T) {
		rows := rowsFor(t, "&view=model&model_name=-2026&model_rule=3")
		require.Len(t, rows, 2)
		assert.Equal(t, "backup-2026", rows[0].(map[string]any)["name"])
		assert.Equal(t, "on-2026", rows[1].(map[string]any)["name"])
	})
}

func TestChannelAnalysisAttemptTiming(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{
		IsStream: true, FirstResponseTime: time.Now().Add(-time.Second),
		OriginModelName: "requested", BillingModelName: "priced",
	}
	service.RequestPolicy(c).BeginAttempt(&model.Channel{Id: 7}, "default")
	other := model.NewLogOther()
	service.AppendRelayLogAdminInfo(c, info, other)
	admin := other.Snapshot()["admin_info"].(map[string]any)
	assert.Equal(t, "requested", admin["requested_model"])
	assert.Equal(t, "priced", admin["billing_model"])
	assert.Positive(t, admin["attempt_start_ms"])
	assert.GreaterOrEqual(t, admin["attempt_end_ms"], admin["attempt_start_ms"])
	assert.NotContains(t, admin, "attempt_ttft_ms", "first response from an earlier attempt must not be reused")
}
