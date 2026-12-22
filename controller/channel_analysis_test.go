package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func migrateChannelAnalysisFixtures(t *testing.T, db *gorm.DB, extra ...any) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(append([]any{
		&model.Channel{}, &model.Model{},
		&model.ChannelAnalysisWindow{}, &model.ChannelAnalysisAggregate{}, &model.ChannelAnalysisAttempt{}, &model.ChannelAnalysisProgress{}, &model.ChannelAnalysisBuild{},
	}, extra...)...))
}

func TestChannelAnalysis(t *testing.T) {
	previousErrorLogs := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = true
	t.Cleanup(func() { constant.ErrorLogEnabled = previousErrorLogs })
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	migrateChannelAnalysisFixtures(t, db, &model.Log{})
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
	migrateChannelAnalysisFixtures(t, db, &model.Log{}, &model.User{})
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
	migrateChannelAnalysisFixtures(t, db, &model.Log{})
	start := time.Now().Add(-48 * time.Hour).Truncate(5 * time.Minute).Unix()
	logs := make([]model.Log, 25001)
	for i := range logs {
		logs[i] = model.Log{
			ChannelId: 1, ModelName: "busy-model", CreatedAt: start + 5, Type: model.LogTypeConsume,
			PromptTokens: 100, CompletionTokens: 10, UseTime: 1,
		}
	}
	require.NoError(t, db.CreateInBatches(logs, 200).Error)
	require.NoError(t, db.Create(&model.Log{ChannelId: 2, ModelName: "quiet-model", CreatedAt: start + 5, Type: model.LogTypeConsume}).Error)
	require.NoError(t, db.Create(&model.Log{
		ChannelId: 1, ModelName: "billing-name", CreatedAt: start + 5, Type: model.LogTypeConsume,
		Other: `{"admin_info":{"requested_model":"quiet-model"}}`,
	}).Error)

	url := fmt.Sprintf("/api/channel/analysis?start_timestamp=%d&end_timestamp=%d", start, start+9)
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

	response = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(response)
	c.Request = httptest.NewRequest(http.MethodGet, url+"&channel=1&model_name=quiet-model&model_rule=0", nil)
	GetChannelAnalysis(c)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"total":1`)
	assert.NotContains(t, response.Body.String(), "billing-name")

	require.NoError(t, perfmetrics.AdvanceChannelAnalysis(t.Context(), time.Unix(start+3600, 0), nil))
	query := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d&channel=1", start, start+299)
	data := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, query)[0]
	require.Equal(t, true, data["success"], data)
	result := data["data"].(map[string]any)
	row := result["rows"].([]any)[0].(map[string]any)
	assert.EqualValues(t, 25002, row["total"])
	assert.EqualValues(t, 2500100, row["input_tokens"])
	assert.InDelta(t, 1000, row["e2e_ms"].([]any)[1], 16)
	assert.EqualValues(t, 300, result["coverage"].(map[string]any)["aggregated_seconds"])
	assert.Equal(t, true, result["coverage"].(map[string]any)["approximate"])
}

func TestChannelAnalysisRollupDatabaseMatrix(t *testing.T) {
	t.Setenv("CHANNEL_ANALYSIS_AGGREGATION_ENABLED", "true")
	master, consumeLogs, errorLogs := common.IsMasterNode, common.LogConsumeEnabled, constant.ErrorLogEnabled
	common.IsMasterNode, common.LogConsumeEnabled, constant.ErrorLogEnabled = true, true, true
	t.Cleanup(func() {
		common.IsMasterNode, common.LogConsumeEnabled, constant.ErrorLogEnabled = master, consumeLogs, errorLogs
	})
	for _, tc := range []struct {
		kind, env string
		dbType    common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite},
		{"mysql", "AUDIT_MYSQL_DSN", common.DatabaseTypeMySQL},
		{"postgres", "AUDIT_POSTGRES_DSN", common.DatabaseTypePostgreSQL},
		{"clickhouse", "AUDIT_CLICKHOUSE_DSN", common.DatabaseTypeClickHouse},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env + " is not configured")
			}
			mainKind, mainDSN, mainType := tc.kind, dsn, tc.dbType
			if tc.dbType == common.DatabaseTypeClickHouse {
				mainKind, mainDSN, mainType = "sqlite", "", common.DatabaseTypeSQLite
			}
			t.Run("fresh startup", func(t *testing.T) {
				db, isolated := newAuditTestDatabase(t, mainKind, mainDSN)
				useLogExportDatabases(t, db, db, mainType, mainType)
				setChannelAnalysisTestDSN(t, mainType, isolated)
				t.Setenv("LOG_SQL_DSN", "")
				startChannelAnalysisTestDB(t)
				startChannelAnalysisTestDB(t)
				assert.True(t, model.DB.Migrator().HasIndex(&model.ChannelAnalysisAggregate{}, "idx_ca_channel_time"))
			})
			t.Run("preserves and summarizes existing logs", func(t *testing.T) {
				db, isolated := newAuditTestDatabase(t, mainKind, mainDSN)
				logDB, logDSN := db, ""
				if tc.dbType == common.DatabaseTypeClickHouse {
					logDB, logDSN = newAuditTestDatabase(t, tc.kind, dsn)
				}
				useLogExportDatabases(t, db, logDB, mainType, tc.dbType)
				setChannelAnalysisTestDSN(t, mainType, isolated)
				t.Setenv("LOG_SQL_DSN", logDSN)
				require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Model{}, &releasedAuditLog{}))
				if logDSN != "" {
					require.NoError(t, model.InitLogDB())
				}
				verifyChannelAnalysisRollup(t)
			})
			t.Run("cleanup preserves retained buckets and leaves gaps visible", func(t *testing.T) {
				db, _ := newAuditTestDatabase(t, mainKind, mainDSN)
				logDB := db
				if tc.dbType == common.DatabaseTypeClickHouse {
					var logDSN string
					logDB, logDSN = newAuditTestDatabase(t, tc.kind, dsn)
					t.Setenv("LOG_SQL_DSN", logDSN)
				}
				useLogExportDatabases(t, db, logDB, mainType, tc.dbType)
				migrateChannelAnalysisFixtures(t, db)
				if tc.dbType == common.DatabaseTypeClickHouse {
					require.NoError(t, model.InitLogDB())
				} else {
					require.NoError(t, logDB.AutoMigrate(&model.Log{}))
				}
				verifyChannelAnalysisCleanup(t)
			})
			t.Run("dense raw and rollup windows resume without publishing partial data", func(t *testing.T) {
				db, isolated := newAuditTestDatabase(t, mainKind, mainDSN)
				logDB, logDSN := db, ""
				if tc.dbType == common.DatabaseTypeClickHouse {
					logDB, logDSN = newAuditTestDatabase(t, tc.kind, dsn)
				}
				useLogExportDatabases(t, db, logDB, mainType, tc.dbType)
				setChannelAnalysisTestDSN(t, mainType, isolated)
				t.Setenv("LOG_SQL_DSN", logDSN)
				startChannelAnalysisTestDB(t)
				verifyDenseChannelAnalysisWindows(t)
			})
			t.Run("concurrent pruning leaves the reader's snapshot intact", func(t *testing.T) {
				db, isolated := newAuditTestDatabase(t, mainKind, mainDSN)
				useLogExportDatabases(t, db, db, mainType, mainType)
				setChannelAnalysisTestDSN(t, mainType, isolated)
				t.Setenv("LOG_SQL_DSN", "")
				startChannelAnalysisTestDB(t)
				verifyChannelAnalysisReadSnapshot(t)
			})
		})
	}
}

func setChannelAnalysisTestDSN(t *testing.T, dbType common.DatabaseType, dsn string) {
	t.Helper()
	if dbType == common.DatabaseTypeSQLite {
		previous := common.SQLitePath
		t.Cleanup(func() { common.SQLitePath = previous })
		common.SQLitePath, dsn = dsn+"?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate", "local"
	}
	t.Setenv("SQL_DSN", dsn)
}

func startChannelAnalysisTestDB(t *testing.T) {
	t.Helper()
	require.NoError(t, model.InitDB())
	db := model.DB
	t.Cleanup(func() {
		pool, err := db.DB()
		if err == nil {
			_ = pool.Close()
		}
	})
	require.NoError(t, model.InitLogDB())
	if model.LOG_DB != db {
		logDB := model.LOG_DB
		t.Cleanup(func() {
			pool, err := logDB.DB()
			if err == nil {
				_ = pool.Close()
			}
		})
	}
}

func verifyChannelAnalysisRollup(t *testing.T) {
	t.Helper()
	yesterday := time.Now().In(time.Local).AddDate(0, 0, -1)
	day := time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 0, 0, 0, 0, time.Local)
	anchor := day.AddDate(0, 0, -30)
	old, recent := anchor.Unix(), day.AddDate(0, 0, -1).Unix()
	require.NoError(t, model.DB.Create(&model.Channel{Id: 17, Name: "West", Models: "demo-fast,demo-slow"}).Error)
	require.NoError(t, model.DB.Create(&model.Model{ModelName: "demo-fast"}).Error)
	timing := func(start, end int64) string {
		return fmt.Sprintf(`{"cache_tokens":10,"admin_info":{"requested_model":"demo-fast","attempt_start_ms":%d,"attempt_end_ms":%d}}`,
			start*1000, end*1000)
	}
	logs := []model.Log{
		{CreatedAt: old, Type: model.LogTypeSystem, RequestId: "seed"},
		{CreatedAt: old + 3602, Type: model.LogTypeConsume, ChannelId: 17, ModelName: "billed-name", Quota: 90, PromptTokens: 70, CompletionTokens: 10, Other: timing(old+3598, old+3602), RequestId: "old-consume"},
		{CreatedAt: old + 3700, Type: model.LogTypeError, ChannelId: 17, ModelName: "demo-fast", Other: `{"status_code":429}`, RequestId: "old-error"},
		{CreatedAt: old + 3701, Type: model.LogTypeRefund, ChannelId: 17, ModelName: "demo-fast", Quota: 20, RequestId: "old-refund"},
		{CreatedAt: old + 3702, Type: model.LogTypeConsume, ChannelId: 17, ModelName: "demo-fast", Quota: 30, Other: `{"is_task":true,"pre_consumed_quota":10,"actual_quota":40}`, RequestId: "old-adjustment"},
		{CreatedAt: recent + 692, Type: model.LogTypeConsume, ChannelId: 17, ModelName: "billed-name", Quota: 40, PromptTokens: 20, CompletionTokens: 5, Other: timing(recent+2, recent+692), RequestId: "recent-consume"},
		{CreatedAt: recent + 308, Type: model.LogTypeConsume, ChannelId: 17, ModelName: "demo-slow", RequestId: "other-model"},
	}
	for i := range logs {
		require.NoError(t, model.LOG_DB.Create(&logs[i]).Error)
	}
	startChannelAnalysisTestDB(t)
	ctx := t.Context()
	query := func(from, until int64, extra string) (map[string]any, []any) {
		t.Helper()
		params := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d&channel=17&model_name=demo-fast&model_rule=0%s", from, until-1, extra)
		response := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, params)[0]
		require.Equal(t, true, response["success"], response)
		data := response["data"].(map[string]any)
		return data["coverage"].(map[string]any), data["rows"].([]any)
	}
	coverage, _ := query(old, day.Unix(), "")
	assert.True(t, coverage["backfilling"].(bool))
	assert.EqualValues(t, day.Unix()-old, coverage["missing_seconds"])

	rollupNow := day.Add(2 * time.Hour)
	require.NoError(t, perfmetrics.AdvanceChannelAnalysis(ctx, rollupNow, nil))
	first, err := model.GetChannelAnalysisProgress(ctx)
	require.NoError(t, err)
	require.Less(t, first.ProcessedUntil, day.Unix())
	startChannelAnalysisTestDB(t)
	for range 9 {
		require.NoError(t, perfmetrics.AdvanceChannelAnalysis(ctx, rollupNow, nil))
	}
	progress, err := model.GetChannelAnalysisProgress(ctx)
	require.NoError(t, err)
	assert.Equal(t, old, progress.AvailableFrom)
	assert.Greater(t, progress.ProcessedUntil, day.Unix())
	require.True(t, model.DB.Migrator().HasIndex(&model.ChannelAnalysisAggregate{}, "idx_ca_channel_time"))
	latestDay, err := model.LatestChannelAnalysisWindow(ctx, 86400)
	require.NoError(t, err)
	assert.Equal(t, recent, latestDay.BucketEnd)
	rollupNow = day.Add(4 * time.Hour)
	require.NoError(t, perfmetrics.AdvanceChannelAnalysis(ctx, rollupNow, nil))

	for _, window := range []struct {
		name      string
		from, to  int64
		wantGrain int64
		calls     int
		busy      float64
	}{
		{"five minute", recent, recent + 300, 300, 0, 298},
		{"hour", recent, recent + 3600, 3600, 1, 690},
		{"day", recent, day.Unix(), 86400, 1, 690},
		{"seven days", day.AddDate(0, 0, -7).Unix(), day.Unix(), 86400, 1, 690},
	} {
		t.Run(window.name, func(t *testing.T) {
			latest, err := model.LatestChannelAnalysisWindow(t.Context(), window.wantGrain)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, latest.BucketEnd, window.to)
			coverage, rows := query(window.from, window.to, "")
			require.Len(t, rows, 1)
			row := rows[0].(map[string]any)
			assert.EqualValues(t, window.to-window.from, coverage["aggregated_seconds"])
			assert.EqualValues(t, window.calls, row["total"])
			assert.EqualValues(t, 1, row["timed_attempts"])
			assert.EqualValues(t, 1, row["peak"])
			assert.InDelta(t, window.busy/float64(window.to-window.from), row["average"], 0.000001)
		})
	}
	coverage, rows := query(old, day.Unix(), "&view=model")
	require.Len(t, rows, 1)
	row := rows[0].(map[string]any)
	assert.Equal(t, "demo-fast", row["name"])
	assert.EqualValues(t, 3, row["total"])
	assert.EqualValues(t, 2, row["success"])
	assert.EqualValues(t, 1, row["failure"])
	assert.EqualValues(t, 2, row["timed_attempts"])
	assert.EqualValues(t, 90, row["input_tokens"])
	assert.EqualValues(t, 15, row["output_tokens"])
	assert.EqualValues(t, 160, row["charged_quota"])
	assert.EqualValues(t, 20, row["refunded_quota"])
	assert.EqualValues(t, 347000, row["e2e_ms"].([]any)[0])
	assert.InDelta(t, 694/float64(day.Unix()-old), row["average"], 0.000001)
	assert.Zero(t, coverage["missing_seconds"])

	require.NoError(t, perfmetrics.PrepareChannelAnalysisLogCleanup(ctx, day.Unix(), rollupNow))
	deleted, err := model.DeleteOldLogBatch(ctx, day.Unix(), 100)
	require.NoError(t, err)
	assert.EqualValues(t, len(logs), deleted)
	require.NoError(t, perfmetrics.AdvanceChannelAnalysis(ctx, rollupNow, nil))
	t.Setenv("CHANNEL_ANALYSIS_AGGREGATION_ENABLED", "false")
	_, retained := query(old, day.Unix(), "&view=model")
	assert.Equal(t, rows, retained)
	coverage, rows = query(old+1, day.Unix(), "")
	assert.Positive(t, coverage["missing_seconds"].(float64))
	assert.EqualValues(t, old, coverage["aligned_start"])
	assert.EqualValues(t, day.Unix()-1, coverage["aligned_end"])
	assert.Contains(t, coverage["grains"], float64(3600))
	require.Len(t, rows, 1)
	assert.InDelta(t, 180/coverage["covered_seconds"].(float64), rows[0].(map[string]any)["rpm"], 0.0000001)
}

func verifyChannelAnalysisCleanup(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	start := time.Now().Add(-48 * time.Hour).Truncate(time.Hour).Unix()
	early := time.Unix(start+4200, 0)
	target := start + 3750
	require.NoError(t, model.DB.Create(&model.Channel{Id: 1, Name: "West", Models: "demo"}).Error)
	for i, ts := range []int64{start + 10, start + 3700, start + 7300} {
		require.NoError(t, model.LOG_DB.Create(&model.Log{
			CreatedAt: ts, Type: model.LogTypeConsume, ChannelId: 1, ModelName: "demo", RequestId: fmt.Sprint(i),
		}).Error)
	}
	require.NoError(t, perfmetrics.AdvanceChannelAnalysis(ctx, early, nil))
	require.ErrorContains(t, perfmetrics.PrepareChannelAnalysisLogCleanup(ctx, target, early), "has not summarized")
	raw, err := model.CountOldLog(ctx, target)
	require.NoError(t, err)
	assert.EqualValues(t, 2, raw)

	t.Setenv("CHANNEL_ANALYSIS_AGGREGATION_ENABLED", "false")
	require.NoError(t, perfmetrics.PrepareChannelAnalysisLogCleanup(ctx, target, early))
	deleted, err := model.DeleteOldLogBatch(ctx, target, 100)
	require.NoError(t, err)
	assert.EqualValues(t, 2, deleted)
	require.NoError(t, perfmetrics.PrepareChannelAnalysisLogCleanup(ctx, target-5, early))
	query := func(until int64) (map[string]any, map[string]any) {
		t.Helper()
		params := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d&channel=1", start, until-1)
		response := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, params)[0]
		require.Equal(t, true, response["success"], response)
		data := response["data"].(map[string]any)
		return data["coverage"].(map[string]any), data["rows"].([]any)[0].(map[string]any)
	}
	coverage, row := query(start + 5400)
	assert.EqualValues(t, 1, row["total"])
	assert.EqualValues(t, 150, coverage["missing_seconds"])

	t.Setenv("CHANNEL_ANALYSIS_AGGREGATION_ENABLED", "true")
	require.NoError(t, perfmetrics.AdvanceChannelAnalysis(ctx, time.Unix(start+10800, 0), nil))
	coverage, row = query(start + 9000)
	assert.EqualValues(t, 2, row["total"])
	assert.EqualValues(t, 150, coverage["missing_seconds"])
	assert.EqualValues(t, 8850, coverage["aggregated_seconds"])
}

func TestChannelAnalysisFiltersThirtyDaysOfAggregates(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	migrateChannelAnalysisFixtures(t, db, &model.Log{})
	oldConsumeLogs, oldErrorLogs := common.LogConsumeEnabled, constant.ErrorLogEnabled
	common.LogConsumeEnabled, constant.ErrorLogEnabled = true, true
	t.Cleanup(func() {
		common.LogConsumeEnabled, constant.ErrorLogEnabled = oldConsumeLogs, oldErrorLogs
	})
	require.NoError(t, db.Create(&model.Channel{Id: 1, Name: "Current East", Models: "qwen3-max"}).Error)
	day := time.Now().AddDate(0, 0, -31).Truncate(24 * time.Hour).Unix()
	ctx := t.Context()
	const daySeconds = 86400
	progress := model.ChannelAnalysisProgress{ID: 1, AvailableFrom: day, ProcessedUntil: day + 30*daySeconds}
	for i := range 30 {
		start := day + int64(i)*daySeconds
		window := model.ChannelAnalysisWindow{
			Grain: daySeconds, BucketStart: start, BucketEnd: start + daySeconds,
			HasOverview: i == 0,
		}
		rows := make([]model.ChannelAnalysisAggregate, 3334)
		for j := range rows {
			name := fmt.Sprintf("other-%d", j)
			rows[j] = model.ChannelAnalysisAggregate{
				Grain: window.Grain, BucketStart: start, ChannelID: j + 1, ModelKey: name,
				ModelName: name, ChannelName: "West", Metrics: []byte(`{"total":1,"success":1}`),
			}
		}
		rows[0].ModelName, rows[0].ChannelName = "qwen3-max@thinking:on", "Former North"
		if window.HasOverview {
			rows[0].Scope = model.ChannelAnalysisAlias
			for _, pair := range rows {
				channel := model.ChannelAnalysisAggregate{
					Grain: daySeconds, BucketStart: start, ChannelID: pair.ChannelID,
					ChannelName: pair.ChannelName, Metrics: pair.Metrics, Scope: model.ChannelAnalysisChannelTotal,
				}
				rows = append(rows, channel)
				if pair.Scope == model.ChannelAnalysisPair {
					modelTotal := model.ChannelAnalysisAggregate{
						Grain: daySeconds, BucketStart: start, ModelKey: pair.ModelKey,
						ModelName: pair.ModelName, Metrics: pair.Metrics, Scope: model.ChannelAnalysisModelTotal,
					}
					rows = append(rows, modelTotal)
				}
			}
		}
		require.NoError(t, model.SaveChannelAnalysisWindows(ctx, []model.ChannelAnalysisWindow{window}, rows, nil, &progress))
	}
	for _, filter := range []string{
		"model_name=qwen3-max&model_rule=0",
		"keyword=current+east",
	} {
		params := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d&%s", day, progress.ProcessedUntil-1, filter)
		response := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, params)[0]
		require.Equal(t, true, response["success"], response)
		data := response["data"].(map[string]any)
		assert.Zero(t, data["coverage"].(map[string]any)["missing_seconds"])
		results := data["rows"].([]any)
		require.Len(t, results, 1)
		row := results[0].(map[string]any)
		assert.Equal(t, "Current East", row["name"])
		assert.EqualValues(t, 30, row["total"])
		assert.Equal(t, "qwen3-max", row["children"].([]any)[0].(map[string]any)["name"])
	}
	for _, view := range []string{"channel", "model"} {
		params := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d&view=%s", day, progress.ProcessedUntil-1, view)
		response := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, params)[0]
		require.Equal(t, true, response["success"], response)
		data := response["data"].(map[string]any)
		assert.Zero(t, data["coverage"].(map[string]any)["missing_seconds"])
		results := data["rows"].([]any)
		require.Len(t, results, 3334)
		for _, result := range results {
			row := result.(map[string]any)
			assert.EqualValues(t, 30, row["total"])
			assert.Equal(t, true, row["has_children"])
			assert.Empty(t, row["children"])
		}
	}
	// Only East crosses both thresholds. The model totals also include West.
	require.NoError(t, db.Model(&model.ChannelAnalysisAggregate{}).
		Where("channel_id = ? AND model_key <> ''", 1).
		Update("metrics", []byte(`{"total":2,"success":1,"failure":1,"ttft":{"v":[2000]}}`)).Error)
	require.NoError(t, db.Create(&model.ChannelAnalysisAggregate{
		Grain: daySeconds, BucketStart: day, ChannelID: 2, ModelKey: "qwen3-max", ModelName: "qwen3-max",
		ChannelName: "West", Metrics: []byte(`{"total":1,"success":1,"ttft":{"v":[2000]}}`),
	}).Error)
	for _, thresholds := range []string{"success_rate_below=80", "ttft_p95_above=1&success_rate_below=80"} {
		params := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d&view=model&%s", day, progress.ProcessedUntil-1, thresholds)
		response := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, params)[0]
		require.Equal(t, true, response["success"], response)
		data := response["data"].(map[string]any)
		assert.Zero(t, data["coverage"].(map[string]any)["missing_seconds"])
		results := data["rows"].([]any)
		require.Equal(t, 1, len(results))
		row := results[0].(map[string]any)
		assert.Equal(t, "qwen3-max", row["name"])
		assert.EqualValues(t, 61, row["total"])
		children := row["children"].([]any)
		require.Len(t, children, 1)
		child := children[0].(map[string]any)
		assert.Equal(t, "Current East", child["name"])
		assert.EqualValues(t, 60, child["total"])
		assert.EqualValues(t, 50, child["success_rate"])
	}
}

func TestChannelAnalysisFiltersLongAttemptsBeforeReadBudget(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	migrateChannelAnalysisFixtures(t, db, &model.Log{})
	require.NoError(t, db.Create(&model.Channel{Id: 1, Name: "Current East", Models: "qwen3-max"}).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 2, Name: "West", Models: "other"}).Error)
	start := time.Now().Add(-48 * time.Hour).Truncate(time.Hour).Unix()
	logs := []model.Log{{CreatedAt: start, Type: model.LogTypeSystem}}
	for _, offset := range []int64{20, 30, 40, 2} {
		duration := int64(2)
		if offset == 2 {
			duration = 690
		}
		end := start + offset + duration
		logs = append(logs, model.Log{
			CreatedAt: end, ChannelId: 1, Type: model.LogTypeConsume, ModelName: "billed-name",
			Other: fmt.Sprintf(`{"admin_info":{"requested_model":"qwen3-max@thinking:on","attempt_start_ms":%d,"attempt_end_ms":%d}}`,
				(start+offset)*1000, end*1000),
		})
	}
	require.NoError(t, db.Create(&logs).Error)
	require.NoError(t, perfmetrics.AdvanceChannelAnalysis(t.Context(), time.Unix(start+4200, 0), nil))

	// These intervals overlap the query, including ones completed after
	// the query's end, but do not match its requested channel/model.
	attempts := make([]model.ChannelAnalysisAttempt, 25001)
	for i := range attempts {
		attempts[i] = model.ChannelAnalysisAttempt{
			ChannelID: 1, ChannelName: "Old East", ModelName: "other", ModelKey: "other",
			StartMS: (start + 1) * 1000, EndMS: (start + 1200) * 1000, CompletedAt: start + 1200,
		}
	}
	require.NoError(t, db.CreateInBatches(&attempts, 200).Error)
	unfiltered := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser,
		fmt.Sprintf("start_timestamp=%d&end_timestamp=%d&channel=1", start+1, start+899))[0]
	require.Equal(t, true, unfiltered["success"], unfiltered)
	data := unfiltered["data"].(map[string]any)
	assert.Equal(t, true, data["coverage"].(map[string]any)["concurrency_unavailable"])
	row := data["rows"].([]any)[0].(map[string]any)
	assert.EqualValues(t, 4, row["total"])
	assert.Nil(t, row["peak"])
	assert.Nil(t, row["average"])

	query := func(filter string) {
		t.Helper()
		params := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d&%s", start+1, start+899, filter)
		response := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, params)[0]
		require.Equal(t, true, response["success"], response)
		data := response["data"].(map[string]any)
		coverage := data["coverage"].(map[string]any)
		assert.Zero(t, coverage["missing_seconds"])
		assert.EqualValues(t, 600, coverage["aggregated_seconds"])
		rows := data["rows"].([]any)
		require.Len(t, rows, 1)
		row := rows[0].(map[string]any)
		assert.EqualValues(t, 4, row["total"])
		assert.EqualValues(t, 4, row["timed_attempts"])
		assert.InDelta(t, 696.0/899, row["average"], 0.000001)
		requested := row["children"].([]any)[0].(map[string]any)
		assert.Equal(t, "qwen3-max", requested["name"])
		assert.Equal(t, row["average"], requested["average"])
	}
	query("channel=1&model_name=qwen3-max&model_rule=0")
	require.NoError(t, db.Model(&model.ChannelAnalysisAttempt{}).Where("model_key = ?", "other").Updates(
		map[string]any{"channel_id": 2, "channel_name": "West"},
	).Error)
	query("keyword=current+east")
}

func TestChannelAnalysisDenseWindowCanResume(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	migrateChannelAnalysisFixtures(t, db, &model.Log{})
	t.Setenv("CHANNEL_ANALYSIS_BATCH_MAX_ROWS", "4")
	start := time.Now().Add(-48 * time.Hour).Truncate(time.Hour).Unix()
	logs := make([]model.Log, 13)
	for i := range logs {
		logs[i] = model.Log{CreatedAt: start + 10, ChannelId: 1, ModelName: "demo", Type: model.LogTypeConsume}
	}
	require.NoError(t, db.Create(&logs).Error)
	now := time.Unix(start+4200, 0)
	require.NoError(t, perfmetrics.AdvanceChannelAnalysis(t.Context(), now, nil))
	progress, err := model.GetChannelAnalysisProgress(t.Context())
	require.NoError(t, err)
	assert.Equal(t, start, progress.ProcessedUntil)
	windows, err := model.ListChannelAnalysisWindows(t.Context(), start, start+300, 300)
	require.NoError(t, err)
	assert.Empty(t, windows)

	require.NoError(t, perfmetrics.AdvanceChannelAnalysis(t.Context(), now, nil))
	require.NoError(t, perfmetrics.AdvanceChannelAnalysis(t.Context(), now, nil))
	response := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser,
		fmt.Sprintf("start_timestamp=%d&end_timestamp=%d&channel=1", start, start+3599))[0]
	require.Equal(t, true, response["success"], response)
	data := response["data"].(map[string]any)
	assert.Zero(t, data["coverage"].(map[string]any)["missing_seconds"])
	assert.EqualValues(t, 13, data["rows"].([]any)[0].(map[string]any)["total"])
}

func verifyDenseChannelAnalysisWindows(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	t.Setenv("CHANNEL_ANALYSIS_BATCH_MAX_ROWS", "4")
	day := time.Now().AddDate(0, 0, -2)
	day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.Local)
	start := day.Unix()
	end := day.AddDate(0, 0, 1)
	// Distinct models also force the hourly and daily rollups to resume.
	// In ClickHouse, the logs can share their timestamp and request ID.
	logs := make([]model.Log, 13)
	for i := range logs {
		logs[i] = model.Log{CreatedAt: start + 10, ChannelId: 1, ModelName: fmt.Sprintf("demo-%d", i%9), Type: model.LogTypeConsume, Quota: 2, RequestId: "same-request"}
	}
	for i := range logs {
		require.NoError(t, model.LOG_DB.Create(&logs[i]).Error)
	}
	now := end.Add(4 * time.Hour)
	require.NoError(t, perfmetrics.AdvanceChannelAnalysis(ctx, now, nil))
	progress, err := model.GetChannelAnalysisProgress(ctx)
	require.NoError(t, err)
	assert.Equal(t, start, progress.ProcessedUntil)
	windows, err := model.ListChannelAnalysisWindows(ctx, start, start+300, 300)
	require.NoError(t, err)
	assert.Empty(t, windows)
	startChannelAnalysisTestDB(t)

	require.NoError(t, perfmetrics.AdvanceChannelAnalysis(ctx, now, nil))
	hour, err := model.LatestChannelAnalysisWindow(ctx, 3600)
	require.NoError(t, err)
	assert.Zero(t, hour.BucketEnd)
	for range 8 {
		require.NoError(t, perfmetrics.AdvanceChannelAnalysis(ctx, now, nil))
	}
	daily, err := model.LatestChannelAnalysisWindow(ctx, 86400)
	require.NoError(t, err)
	assert.Equal(t, end.Unix(), daily.BucketEnd)
	require.NoError(t, perfmetrics.PrepareChannelAnalysisLogCleanup(ctx, end.Unix(), now))
	deleted, err := model.DeleteOldLogBatch(ctx, end.Unix(), 100)
	require.NoError(t, err)
	assert.EqualValues(t, 13, deleted)

	params := fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", start, end.Unix()+3599)
	for _, view := range []string{"channel", "model"} {
		response := callLogHandler(t, GetChannelAnalysis, 1, common.RoleAdminUser, params+"&view="+view)[0]
		require.Equal(t, true, response["success"], response)
		data := response["data"].(map[string]any)
		assert.Zero(t, data["coverage"].(map[string]any)["missing_seconds"])
		assert.Contains(t, data["coverage"].(map[string]any)["grains"], float64(86400))
		var total, quota float64
		for _, result := range data["rows"].([]any) {
			row := result.(map[string]any)
			total += row["total"].(float64)
			quota += row["charged_quota"].(float64)
			assert.Equal(t, true, row["has_children"])
			assert.Empty(t, row["children"])
		}
		assert.EqualValues(t, 13, total)
		assert.EqualValues(t, 26, quota)
	}
}

func verifyChannelAnalysisReadSnapshot(t *testing.T) {
	t.Helper()
	const start, until = int64(3600), int64(3900)
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	window := model.ChannelAnalysisWindow{Grain: 300, BucketStart: start, BucketEnd: until}
	row := model.ChannelAnalysisAggregate{
		Grain: 300, BucketStart: start, ChannelID: 1, ModelKey: "demo", ModelName: "demo", Metrics: []byte(`{"total":1,"success":1}`),
	}
	progress := model.ChannelAnalysisProgress{ID: 1, AvailableFrom: start, ProcessedUntil: until, RawLogsAvailableFrom: until}
	require.NoError(t, model.SaveChannelAnalysisWindows(ctx, []model.ChannelAnalysisWindow{window}, []model.ChannelAnalysisAggregate{row}, nil, &progress))

	type queryKey struct{}
	reading, pruned := make(chan struct{}), make(chan struct{})
	require.NoError(t, model.DB.Callback().Row().Before("gorm:row").Register("hold-analysis-aggregate", func(tx *gorm.DB) {
		if tx.Statement.Context.Value(queryKey{}) == true && tx.Statement.Table == "channel_analysis_aggregates" {
			close(reading)
			select {
			case <-pruned:
			case <-ctx.Done():
			}
		}
	}))
	result := make(chan error, 1)
	query := perfmetrics.ChannelAnalysisQuery{LogFilter: model.LogFilter{StartTimestamp: start, EndTimestamp: until - 1}}
	var rows []perfmetrics.ChannelAnalysisRow
	var coverage perfmetrics.ChannelAnalysisCoverage
	go func() {
		var err error
		rows, coverage, err = perfmetrics.QueryChannelAnalysis(context.WithValue(ctx, queryKey{}, true), query)
		result <- err
	}()
	select {
	case <-reading:
	case err := <-result:
		t.Fatalf("read didn't reach aggregates: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	err := model.PruneChannelAnalysisWindows(ctx, 300, until)
	close(pruned)
	require.NoError(t, <-result)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, 1, rows[0].Total)
	assert.Zero(t, coverage.MissingSeconds)

	rows, coverage, err = perfmetrics.QueryChannelAnalysis(ctx, query)
	require.NoError(t, err)
	assert.Empty(t, rows)
	assert.EqualValues(t, 300, coverage.MissingSeconds)
}

func TestChannelAnalysisPruneHidesPartialWindow(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	migrateChannelAnalysisFixtures(t, db)
	ctx := t.Context()
	const start = int64(3600)
	windows := []model.ChannelAnalysisWindow{
		{Grain: 300, BucketStart: start, BucketEnd: start + 300},
		{Grain: 300, BucketStart: start + 300, BucketEnd: start + 600},
		{Grain: 3600, BucketStart: start, BucketEnd: start + 3600},
	}
	rows := make([]model.ChannelAnalysisAggregate, 1001)
	for i := range rows {
		rows[i] = model.ChannelAnalysisAggregate{
			Grain: 300, BucketStart: start, ChannelID: 1, ModelKey: fmt.Sprint(i), ModelName: fmt.Sprint(i), Metrics: []byte(`{"total":1}`),
		}
	}
	require.NoError(t, model.SaveChannelAnalysisWindows(ctx, windows, rows, nil, nil))
	require.NoError(t, model.PruneChannelAnalysisWindows(ctx, 300, start+3600))
	visible, err := model.ListChannelAnalysisWindows(ctx, start, start+3600, 3600)
	require.NoError(t, err)
	require.Len(t, visible, 2)
	assert.EqualValues(t, 3600, visible[0].Grain)
	assert.EqualValues(t, start+300, visible[1].BucketStart)
	var count int64
	require.NoError(t, db.Model(&model.ChannelAnalysisAggregate{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, model.PruneChannelAnalysisWindows(ctx, 300, start+3600))
	visible, err = model.ListChannelAnalysisWindows(ctx, start, start+3600, 3600)
	require.NoError(t, err)
	require.Len(t, visible, 1)
	assert.EqualValues(t, 3600, visible[0].Grain)
	require.NoError(t, db.Model(&model.ChannelAnalysisAggregate{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestChannelAnalysisUsesCurrentConfiguration(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	logDB, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, logDB, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	migrateChannelAnalysisFixtures(t, db)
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
