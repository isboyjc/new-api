package router

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/plugins"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestListModelsSupportsOpenAIAndGeminiAuthentication(t *testing.T) {
	setupRelayRouterTestDB(t)

	user := model.User{
		Username: "models-user",
		Status:   common.UserStatusEnabled,
		Group:    "default",
		Quota:    100,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{
		UserId:         user.Id,
		Key:            "modelstestkey",
		Status:         common.TokenStatusEnabled,
		ExpiredTime:    -1,
		UnlimitedQuota: true,
	}).Error)

	engine := gin.New()
	SetRelayRouter(engine)

	tests := []struct {
		name           string
		path           string
		headerName     string
		expectedObject string
		expectedField  string
	}{
		{
			name:           "OpenAI bearer token",
			path:           "/v1/models",
			headerName:     "Authorization",
			expectedObject: "list",
			expectedField:  "data",
		},
		{
			name:          "Gemini API key header",
			path:          "/v1/models",
			headerName:    "x-goog-api-key",
			expectedField: "models",
		},
		{
			name:          "Gemini API key query",
			path:          "/v1/models?key=modelstestkey",
			expectedField: "models",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			if test.headerName != "" {
				value := "modelstestkey"
				if test.headerName == "Authorization" {
					value = "Bearer " + value
				}
				request.Header.Set(test.headerName, value)
			}

			engine.ServeHTTP(recorder, request)

			require.Equal(t, http.StatusOK, recorder.Code)
			var payload map[string]any
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &payload))
			assert.Contains(t, payload, test.expectedField)
			assert.NotContains(t, payload, "error")
			if test.expectedObject != "" {
				assert.Equal(t, test.expectedObject, payload["object"])
			}
		})
	}
}

func TestGeminiRelayHandsLongRunningPredictionToPluginRoute(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, i18n.Init())
	user := model.User{Username: "veo-user", Status: common.UserStatusEnabled, Group: "default", Quota: 100}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Create(&model.Token{UserId: user.Id, Key: "veotestkey", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}).Error)

	engine := gin.New()
	SetRelayRouter(engine)
	source, err := plugins.Source("google")
	require.NoError(t, err)
	registry := jsplugin.NewRegistry()
	_, err = registry.RegisterFactory(source, jsplugin.Options{Key: "google"})
	require.NoError(t, err)
	// The plugin route authenticates as in production, then names itself.
	handlers := func(generation *jsplugin.RoutingGeneration, group jsplugin.RouteGroup) []gin.HandlerFunc {
		production := productionPluginRouteHandlers(generation, group)
		return []gin.HandlerFunc{production[0], production[1], production[2], func(c *gin.Context) {
			c.String(http.StatusOK, "plugin %s for user %d", group.Bindings[0].Plugin.Meta.Key, c.GetInt("id"))
		}}
	}
	require.NoError(t, registry.SetGenerationPreparer(newPluginGenerationBuilder(engine.Routes(), nil, handlers).prepare))
	require.Empty(t, registry.RoutingErrors())
	previousRegistry := defaultPluginDispatcher.registry
	defaultPluginDispatcher.registry = registry
	t.Cleanup(func() { defaultPluginDispatcher.registry = previousRegistry })
	engine.NoRoute(defaultPluginDispatcher.dispatch)

	for _, testCase := range []struct {
		method   string
		path     string
		toPlugin bool
	}{
		{method: http.MethodPost, path: "/v1beta/models/veo-3.1-generate-preview:predictLongRunning", toPlugin: true},
		{method: http.MethodGet, path: "/v1beta/models/veo-3.1-generate-preview/operations/task_sample", toPlugin: true},
		{method: http.MethodPost, path: "/v1beta/models/gemini-2.5-flash:generateContent"},
	} {
		t.Run(testCase.path, func(t *testing.T) {
			request := httptest.NewRequest(testCase.method, testCase.path, strings.NewReader(`{}`))
			request.Header.Set("x-goog-api-key", "veotestkey")
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, request)

			if testCase.toPlugin {
				assert.Equal(t, fmt.Sprintf("plugin google for user %d", user.Id), recorder.Body.String())
				return
			}
			// The relay looks for a Gemini channel serving the model; there is none.
			assert.Equal(t, http.StatusNotFound, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"code":"model_not_found"`)
		})
	}
}

func TestChannelAnalysisSharesDatabaseWithRelay(t *testing.T) {
	_, sqliteOptions, found := strings.Cut(common.SQLitePath, "?")
	require.True(t, found)
	setupRelayRouterDatabase(t, "local", t.TempDir()+"/gateway.db?"+sqliteOptions)
	h := startRelayHarness(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.Model{}, &model.ChannelAnalysisWindow{}, &model.ChannelAnalysisAggregate{}, &model.ChannelAnalysisAttempt{}, &model.ChannelAnalysisProgress{}, &model.ChannelAnalysisBuild{},
	))
	h.install(t, h.newChannel(constant.ChannelTypeOpenAI, "upstream-key"))
	const url = "/api/channel/analysis?start_timestamp=100&end_timestamp=109"
	type analysisRequestKey struct{}
	reading, finished := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), analysisRequestKey{}, reading))
	defer cancel()
	require.NoError(t, model.DB.Callback().Row().After("gorm:row").Register("hold-analysis-reader", func(tx *gorm.DB) {
		if started, ok := tx.Statement.Context.Value(analysisRequestKey{}).(chan struct{}); ok {
			close(started)
			<-tx.Statement.Context.Done()
		}
	}))
	engine := gin.New()
	engine.GET("/api/channel/analysis", controller.GetChannelAnalysis)
	go func() {
		defer close(finished)
		engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, url, nil))
	}()
	t.Cleanup(func() {
		cancel()
		<-finished
	})
	select {
	case <-reading:
	case <-finished:
		t.Fatal("analysis did not reach the log database")
	}

	busy := httptest.NewRecorder()
	engine.ServeHTTP(busy, httptest.NewRequest(http.MethodGet, url, nil))
	require.Equal(t, http.StatusTooManyRequests, busy.Code, busy.Body.String())

	outcome := h.post(t, "/v1/chat/completions", relayTestBody)
	require.Equal(t, http.StatusOK, outcome.status, outcome.body)
	assert.Contains(t, outcome.body, `"content":"hi"`)
	assert.Positive(t, outcome.quota)
	assert.Equal(t, outcome.quota, outcome.log.Quota)
	select {
	case <-finished:
		t.Fatal("relay did not finish while the analysis query was open")
	default:
	}

	cancel()
	<-finished

	deadline := httptest.NewRecorder()
	deadlineCtx := context.WithValue(t.Context(), analysisRequestKey{}, make(chan struct{}))
	engine.ServeHTTP(deadline, httptest.NewRequestWithContext(deadlineCtx, http.MethodGet, url, nil))
	require.Equal(t, http.StatusUnprocessableEntity, deadline.Code, deadline.Body.String())
	assert.Contains(t, deadline.Body.String(), "Channel analysis exceeded its query budget.")
	assert.NotContains(t, deadline.Body.String(), `"rows"`)

	available := httptest.NewRecorder()
	engine.ServeHTTP(available, httptest.NewRequest(http.MethodGet, url, nil))
	assert.Equal(t, http.StatusOK, available.Code, available.Body.String())
	assert.Contains(t, available.Body.String(), `"success":true`)
}

func TestChannelAnalysisBackfillWithGatewayTraffic(t *testing.T) {
	h := newRelayHarness(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.Model{}, &model.ChannelAnalysisWindow{}, &model.ChannelAnalysisAggregate{}, &model.ChannelAnalysisAttempt{}, &model.ChannelAnalysisProgress{}, &model.ChannelAnalysisBuild{},
	))
	channel := h.install(t, h.newChannel(constant.ChannelTypeOpenAI, "upstream-key"))
	start := time.Now().Add(-48 * time.Hour).Truncate(time.Hour).Unix()
	require.NoError(t, model.LOG_DB.Create(&model.Log{
		CreatedAt: start + 10, Type: model.LogTypeConsume, ChannelId: channel.Id, ModelName: relayTestModel,
		Quota: 10, PromptTokens: 20, CompletionTokens: 2,
	}).Error)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	batchCommitted, resume, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var backfillErr error
	go func() {
		defer close(finished)
		backfillErr = perfmetrics.AdvanceChannelAnalysis(ctx, time.Unix(start+7800, 0), func(_, _ int) {
			select {
			case <-batchCommitted:
				return
			default:
				close(batchCommitted)
			}
			select {
			case <-resume:
			case <-ctx.Done():
			}
		})
	}()
	t.Cleanup(func() { <-finished })
	select {
	case <-batchCommitted:
	case <-finished:
		t.Fatalf("no analysis batch committed: %v", backfillErr)
	case <-ctx.Done():
		t.Fatal("timed out waiting for an analysis batch")
	}

	outcome := h.post(t, "/v1/chat/completions", relayTestBody)
	require.Equal(t, http.StatusOK, outcome.status, outcome.body)
	assert.Contains(t, outcome.body, `"content":"hi"`)
	assert.Positive(t, outcome.quota)
	assert.Equal(t, outcome.quota, outcome.log.Quota)
	assert.Equal(t, channel.Id, outcome.log.ChannelId)

	close(resume)
	<-finished
	require.NoError(t, backfillErr)
	require.NoError(t, perfmetrics.PrepareChannelAnalysisLogCleanup(t.Context(), start+3600, time.Now()))
	deleted, err := model.DeleteOldLogBatch(t.Context(), start+3600, 100)
	require.NoError(t, err)
	assert.EqualValues(t, 1, deleted)
	require.NoError(t, model.LOG_DB.First(&model.Log{}, outcome.log.Id).Error)

	resp := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(resp)
	c.Request = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/channel/analysis?start_timestamp=%d&end_timestamp=%d&channel=%d", start, start+3599, channel.Id), nil)
	controller.GetChannelAnalysis(c)
	assert.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	assert.Contains(t, resp.Body.String(), `"total":1`)
	assert.Contains(t, resp.Body.String(), `"charged_quota":10`)
	assert.Contains(t, resp.Body.String(), `"missing_seconds":0`)
}

func TestChannelAnalysisBackfillDoesNotBlockPostgresGateway(t *testing.T) {
	dsn := os.Getenv("AUDIT_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("AUDIT_POSTGRES_DSN is not configured")
	}
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	require.True(t, net.ParseIP(parsed.Hostname()).IsLoopback())
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	pool, err := admin.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	database := fmt.Sprintf("newapi_relay_analysis_%d", time.Now().UnixNano())
	require.NoError(t, admin.Exec("CREATE DATABASE "+database).Error)
	t.Cleanup(func() { require.NoError(t, admin.Exec("DROP DATABASE "+database).Error) })
	parsed.Path = "/" + database

	setupRelayRouterDatabase(t, parsed.String(), "")
	h := startRelayHarness(t)
	require.NoError(t, model.DB.AutoMigrate(
		&model.Model{}, &model.ChannelAnalysisWindow{}, &model.ChannelAnalysisAggregate{}, &model.ChannelAnalysisAttempt{}, &model.ChannelAnalysisProgress{}, &model.ChannelAnalysisBuild{},
	))
	channel := h.install(t, h.newChannel(constant.ChannelTypeOpenAI, "upstream-key"))
	start := time.Now().Add(-48 * time.Hour).Truncate(time.Hour).Unix()
	require.NoError(t, model.LOG_DB.Create(&model.Log{
		CreatedAt: start + 10, Type: model.LogTypeConsume, ChannelId: channel.Id, ModelName: relayTestModel,
		Quota: 10, PromptTokens: 20, CompletionTokens: 2,
	}).Error)
	baselineStart := time.Now()
	baseline := h.post(t, "/v1/chat/completions", relayTestBody)
	t.Logf("baseline local relay: %s", time.Since(baselineStart))
	require.Equal(t, http.StatusOK, baseline.status, baseline.body)
	require.Positive(t, baseline.quota)

	type backfillKey struct{}
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), backfillKey{}, true), 10*time.Second)
	reading, writing := make(chan struct{}), make(chan struct{})
	resumeRead, resumeWrite := make(chan struct{}), make(chan struct{})
	hold := func(tx *gorm.DB, table string, reached chan struct{}, resume <-chan struct{}) {
		if tx.Statement.Context.Value(backfillKey{}) != true || tx.Statement.Table != table {
			return
		}
		select {
		case <-reached:
			return
		default:
			close(reached)
		}
		select {
		case <-resume:
		case <-ctx.Done():
		}
	}
	require.NoError(t, model.DB.Callback().Row().After("gorm:row").Register("hold-rollup-log-cursor", func(tx *gorm.DB) {
		hold(tx, "logs", reading, resumeRead)
	}))
	require.NoError(t, model.DB.Callback().Create().After("gorm:create").Before("gorm:commit_or_rollback_transaction").
		Register("hold-rollup-transaction", func(tx *gorm.DB) {
			hold(tx, "channel_analysis_aggregates", writing, resumeWrite)
		}))
	finished := make(chan struct{})
	var backfillErr error
	go func() {
		defer close(finished)
		backfillErr = perfmetrics.AdvanceChannelAnalysis(ctx, time.Unix(start+7800, 0), nil)
	}()
	defer func() {
		cancel()
		<-finished
	}()
	for _, phase := range []struct {
		name    string
		reached <-chan struct{}
		resume  chan struct{}
	}{
		{"open raw-log cursor", reading, resumeRead},
		{"uncommitted rollup writes", writing, resumeWrite},
	} {
		select {
		case <-phase.reached:
		case <-finished:
			t.Fatalf("backfill stopped before %s: %v", phase.name, backfillErr)
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", phase.name, ctx.Err())
		}
		for range 3 {
			started := time.Now()
			outcome := h.post(t, "/v1/chat/completions", relayTestBody)
			t.Logf("local relay with %s: %s", phase.name, time.Since(started))
			require.NoError(t, ctx.Err())
			require.Equal(t, http.StatusOK, outcome.status, outcome.body)
			assert.Equal(t, baseline.body, outcome.body)
			assert.Equal(t, baseline.quota, outcome.quota)
			assert.Equal(t, outcome.quota, outcome.log.Quota)
			assert.Equal(t, baseline.log.PromptTokens, outcome.log.PromptTokens)
			assert.Equal(t, baseline.log.CompletionTokens, outcome.log.CompletionTokens)
			assert.Equal(t, channel.Id, outcome.log.ChannelId)
		}
		close(phase.resume)
	}
	<-finished
	require.NoError(t, backfillErr)
}

func setupRelayRouterTestDB(t *testing.T) {
	t.Helper()
	path := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	setupRelayRouterDatabase(t, "local", path)
}

func setupRelayRouterDatabase(t *testing.T, dsn, sqlitePath string) {
	t.Helper()

	gin.SetMode(gin.TestMode)
	originalIsMasterNode := common.IsMasterNode
	originalRedisEnabled := common.RedisEnabled
	originalSQLitePath := common.SQLitePath
	originalMainDatabaseType := common.MainDatabaseType()
	originalLogDatabaseType := common.LogDatabaseType()
	originalDB, originalLogDB := model.DB, model.LOG_DB

	common.IsMasterNode = false
	common.RedisEnabled = false
	common.SQLitePath = sqlitePath
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	t.Setenv("SQL_DSN", dsn)
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitDB())
	model.LOG_DB = model.DB
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}, &model.Ability{}))

	t.Cleanup(func() {
		if sqlDB, err := model.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		common.IsMasterNode = originalIsMasterNode
		common.RedisEnabled = originalRedisEnabled
		common.SQLitePath = originalSQLitePath
		common.SetDatabaseTypes(originalMainDatabaseType, originalLogDatabaseType)
		model.DB, model.LOG_DB = originalDB, originalLogDB
	})
}
