package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// useRelayErrorLogDatabase points the main and log databases at a fresh
// SQLite database with error logs on and returns a request context of user 7.
func useRelayErrorLogDatabase(t *testing.T) (*gorm.DB, *gin.Context) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousRedisEnabled := common.RedisEnabled
	previousMainDatabaseType := common.MainDatabaseType()
	previousLogDatabaseType := common.LogDatabaseType()
	previousErrorLogEnabled := constant.ErrorLogEnabled

	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(&model.User{}, &model.Channel{}, &model.Log{}))
	model.DB, model.LOG_DB = database, database
	common.RedisEnabled = false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	constant.ErrorLogEnabled = true
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.RedisEnabled = previousRedisEnabled
		common.SetDatabaseTypes(previousMainDatabaseType, previousLogDatabaseType)
		constant.ErrorLogEnabled = previousErrorLogEnabled
		require.NoError(t, sqlDB.Close())
	})

	require.NoError(t, database.Create(&model.User{Id: 7, Username: "log-owner", Group: "default"}).Error)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Set("id", 7)
	ctx.Set("username", "log-owner")
	ctx.Set("token_name", "test-token")
	ctx.Set("token_id", 11)
	ctx.Set("original_model", "gpt-test")
	ctx.Set("group", "default")
	common.SetContextKey(ctx, constant.ContextKeyRequestStartTime, time.Now().Add(-time.Second))
	return database, ctx
}

func TestProcessChannelErrorUsesSnapshotWithoutLeakingChannelMetadata(t *testing.T) {
	database, ctx := useRelayErrorLogDatabase(t)
	ctx.Set("channel_id", 202)
	ctx.Set("channel_name", "mutable-context-channel")
	ctx.Set("channel_type", 9)
	ctx.Set("use_channel", []string{"101"})

	channelSnapshot := types.ChannelError{
		ChannelId:   101,
		ChannelType: 1,
		ChannelName: "snapshot-channel",
		AutoBan:     false,
	}
	apiErr := types.NewOpenAIError(errors.New("upstream failed"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway)

	processChannelError(ctx, channelSnapshot, apiErr, nil)

	var stored model.Log
	require.NoError(t, database.First(&stored).Error)
	assert.Equal(t, channelSnapshot.ChannelId, stored.ChannelId)
	storedOther, err := common.StrToMap(stored.Other)
	require.NoError(t, err)
	assert.Equal(t, float64(http.StatusBadGateway), storedOther["status_code"])
	for _, key := range []string{"channel_id", "channel_name", "channel_type"} {
		assert.NotContains(t, storedOther, key)
	}
	adminInfo, ok := storedOther["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, []any{"101"}, adminInfo["use_channel"])

	logs, total, err := model.GetUserLogs(7, model.LogFilter{Type: model.LogTypeError}, 0, 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, logs, 1)
	assert.Equal(t, channelSnapshot.ChannelId, logs[0].ChannelId)
	assert.Empty(t, logs[0].ChannelName)
	userOther, err := common.StrToMap(logs[0].Other)
	require.NoError(t, err)
	assert.NotContains(t, userOther, "admin_info")
	for _, key := range []string{"channel_id", "channel_name", "channel_type"} {
		assert.NotContains(t, userOther, key)
	}
}

func TestRetriedAttemptErrorLogIsHiddenFromUser(t *testing.T) {
	database, ctx := useRelayErrorLogDatabase(t)
	retried := types.NewOpenAIError(errors.New("first channel failed"), types.ErrorCodeBadResponseStatusCode, http.StatusUnauthorized)
	final := types.NewOpenAIError(errors.New("second channel failed"), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway)

	service.RecordPolicyFailure(ctx, 101, retried, service.PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"})
	processChannelError(ctx, types.ChannelError{ChannelId: 101}, retried, nil)
	service.RecordPolicyFailure(ctx, 102, final, service.PolicyDecision{Action: "stop", Reason: "retry_exhausted", Source: "system"})
	processChannelError(ctx, types.ChannelError{ChannelId: 102}, final, nil)

	var stored []model.Log
	require.NoError(t, database.Order("id").Find(&stored).Error)
	require.Len(t, stored, 2)
	assert.Equal(t, model.LogTypeRetryError, stored[0].Type)
	assert.Equal(t, 101, stored[0].ChannelId)
	assert.Equal(t, model.LogTypeError, stored[1].Type)
	assert.Equal(t, 102, stored[1].ChannelId)

	userLogs, total, err := model.GetUserLogs(7, model.LogFilter{}, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, userLogs, 1)
	assert.Equal(t, model.LogTypeError, userLogs[0].Type)

	retryOnly, retryTotal, err := model.GetUserLogs(7, model.LogFilter{Type: model.LogTypeRetryError}, 0, 10)
	require.NoError(t, err)
	assert.Zero(t, retryTotal)
	assert.Empty(t, retryOnly)

	var exported []int
	require.NoError(t, model.StreamUserLogs(context.Background(), 7, model.LogFilter{}, func(log *model.Log) error {
		exported = append(exported, log.Type)
		return nil
	}))
	assert.Equal(t, []int{model.LogTypeError}, exported)

	tokenLogs, err := model.GetLogByTokenId(11)
	require.NoError(t, err)
	require.Len(t, tokenLogs, 1)
	assert.Equal(t, model.LogTypeError, tokenLogs[0].Type)

	adminLogs, adminTotal, err := model.GetAllLogs(model.LogFilter{Type: model.LogTypeRetryError}, 0, 10)
	require.NoError(t, err)
	assert.Equal(t, int64(1), adminTotal)
	require.Len(t, adminLogs, 1)
	assert.Equal(t, 101, adminLogs[0].ChannelId)
}

func TestFinalRelayErrorLogBackfillsRequestsWithOnlyRetriedAttempts(t *testing.T) {
	retryDecision := service.PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"}
	stopDecision := service.PolicyDecision{Action: "stop", Reason: "retry_exhausted", Source: "system"}
	attemptErr := func(message string) *types.NewAPIError {
		return types.NewOpenAIError(errors.New(message), types.ErrorCodeBadResponseStatusCode, http.StatusUnauthorized)
	}
	noChannel := types.NewError(errors.New("no available channel"), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())

	cases := []struct {
		name      string
		decisions []service.PolicyDecision
		final     func(attempts []*types.NewAPIError) *types.NewAPIError
		wantTypes []int
		wantUser  []string
	}{
		{
			name:      "retried attempt then no channel",
			decisions: []service.PolicyDecision{retryDecision},
			final:     func([]*types.NewAPIError) *types.NewAPIError { return noChannel },
			wantTypes: []int{model.LogTypeRetryError, model.LogTypeError},
			wantUser:  []string{"status_code=500, no available channel"},
		},
		{
			name:      "retry decided on the last allowed attempt",
			decisions: []service.PolicyDecision{retryDecision, retryDecision},
			final:     func(attempts []*types.NewAPIError) *types.NewAPIError { return attempts[1] },
			wantTypes: []int{model.LogTypeRetryError, model.LogTypeRetryError, model.LogTypeError},
			wantUser:  []string{"status_code=401, attempt 2"},
		},
		{
			name:      "final attempt already visible",
			decisions: []service.PolicyDecision{retryDecision, stopDecision},
			final:     func(attempts []*types.NewAPIError) *types.NewAPIError { return attempts[1] },
			wantTypes: []int{model.LogTypeRetryError, model.LogTypeError},
			wantUser:  []string{"status_code=401, attempt 2"},
		},
		{
			name:      "request failed before any attempt",
			final:     func([]*types.NewAPIError) *types.NewAPIError { return noChannel },
			wantTypes: []int{},
			wantUser:  []string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			database, ctx := useRelayErrorLogDatabase(t)
			attempts := make([]*types.NewAPIError, 0, len(tc.decisions))
			for i, decision := range tc.decisions {
				err := attemptErr(fmt.Sprintf("attempt %d", i+1))
				attempts = append(attempts, err)
				service.RecordPolicyFailure(ctx, 101+i, err, decision)
				processChannelError(ctx, types.ChannelError{ChannelId: 101 + i}, err, nil)
			}

			service.RecordFinalRelayErrorLog(ctx, 0, tc.final(attempts), nil, 0)

			var storedTypes []int
			require.NoError(t, database.Model(&model.Log{}).Order("id").Pluck("type", &storedTypes).Error)
			assert.Equal(t, tc.wantTypes, storedTypes)
			userLogs, _, err := model.GetUserLogs(7, model.LogFilter{}, 0, 10)
			require.NoError(t, err)
			userContents := make([]string, 0, len(userLogs))
			for _, log := range userLogs {
				userContents = append(userContents, log.Content)
			}
			assert.Equal(t, tc.wantUser, userContents)
		})
	}
}

func TestUserErrorLogShowsClientStatusCode(t *testing.T) {
	database, ctx := useRelayErrorLogDatabase(t)
	service.UseClientStatusInErrorLogs(ctx)
	retried := types.NewOpenAIError(errors.New("attempt 1"), types.ErrorCodeBadResponseStatusCode, http.StatusUnauthorized)
	final := types.NewOpenAIError(errors.New("attempt 2"), types.ErrorCodeBadResponseStatusCode, http.StatusUnauthorized)
	noChannel := types.NewError(errors.New("no available channel"), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())

	service.RecordPolicyFailure(ctx, 101, retried, service.PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"})
	processChannelError(ctx, types.ChannelError{ChannelId: 101}, retried, nil)
	service.RecordPolicyFailure(ctx, 101, final, service.PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"})
	processChannelError(ctx, types.ChannelError{ChannelId: 101}, final, nil)

	var stored []model.Log
	require.NoError(t, database.Order("id").Find(&stored).Error)
	require.Len(t, stored, 2)
	assert.Equal(t, model.LogTypeRetryError, stored[0].Type)
	assert.Equal(t, "status_code=401, attempt 1", stored[0].Content)
	assert.Equal(t, model.LogTypeError, stored[1].Type)
	assert.Equal(t, "status_code=502, attempt 2", stored[1].Content)
	storedOther, err := common.StrToMap(stored[1].Other)
	require.NoError(t, err)
	assert.Equal(t, float64(http.StatusBadGateway), storedOther["status_code"])
	adminInfo, ok := storedOther["admin_info"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(http.StatusUnauthorized), adminInfo["upstream_status_code"])

	userLogs, _, err := model.GetUserLogs(7, model.LogFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, userLogs, 1)
	assert.Equal(t, "status_code=502, attempt 2", userLogs[0].Content)
	userOther, err := common.StrToMap(userLogs[0].Other)
	require.NoError(t, err)
	assert.Equal(t, float64(http.StatusBadGateway), userOther["status_code"])
	assert.NotContains(t, userOther, "admin_info")

	// A status code the client mapping keeps adds no upstream status code.
	require.NoError(t, database.Where("1 = 1").Delete(&model.Log{}).Error)
	service.RecordRelayErrorLog(ctx, 0, noChannel, nil)
	var kept model.Log
	require.NoError(t, database.First(&kept).Error)
	assert.Equal(t, "status_code=500, no available channel", kept.Content)
	keptOther, err := common.StrToMap(kept.Other)
	require.NoError(t, err)
	if keptAdmin, ok := keptOther["admin_info"].(map[string]any); ok {
		assert.NotContains(t, keptAdmin, "upstream_status_code")
	}
}

func TestUserFacingErrorHidesUpstreamAccountDetails(t *testing.T) {
	const capMessage = `usage cap reached: Claude Code (JerrodZapata806360@hotmail.com) is at 14% of its "7 days" window; raise the cap in magpie`
	const authMessage = "Claude Code: Claude Code could not authenticate jane.doe@example.co.uk; sign in again in Magpie"
	require.NoError(t, i18n.Init())
	cases := []struct {
		name       string
		err        *types.NewAPIError
		wantClient func(ctx *gin.Context) string
	}{
		{
			name: "upstream 429 becomes the saturation notice",
			err:  types.WithClaudeError(types.ClaudeError{Type: "rate_limit_error", Message: capMessage}, http.StatusTooManyRequests),
			wantClient: func(ctx *gin.Context) string {
				return i18n.T(ctx, i18n.MsgRelayGroupUpstreamSaturated)
			},
		},
		{
			name: "other upstream errors mask emails and magpie",
			err:  types.WithOpenAIError(types.OpenAIError{Type: "api_error", Message: authMessage}, http.StatusBadGateway),
			wantClient: func(*gin.Context) string {
				return "Claude Code: Claude Code could not authenticate ***; sign in again in ***"
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, ctx := useRelayErrorLogDatabase(t)
			upstreamContent := fmt.Sprintf("status_code=%d, %s", tc.err.StatusCode, tc.err.Error())
			wantClient := tc.wantClient(ctx)
			require.NotEqual(t, i18n.MsgRelayGroupUpstreamSaturated, wantClient)

			// A retried attempt with the same error keeps the upstream text.
			retried := *tc.err
			service.RecordPolicyFailure(ctx, 101, &retried, service.PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"})
			processChannelError(ctx, types.ChannelError{ChannelId: 101}, &retried, nil)
			service.RecordPolicyFailure(ctx, 102, tc.err, service.PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"})
			processChannelError(ctx, types.ChannelError{ChannelId: 102}, tc.err, nil)

			userLogs, _, err := model.GetUserLogs(7, model.LogFilter{}, 0, 10)
			require.NoError(t, err)
			require.Len(t, userLogs, 1)
			assert.Equal(t, fmt.Sprintf("status_code=%d, %s", tc.err.StatusCode, wantClient), userLogs[0].Content)
			assert.NotContains(t, userLogs[0].Other, upstreamContent)

			adminLogs, _, err := model.GetAllLogs(model.LogFilter{}, 0, 10)
			require.NoError(t, err)
			model.FormatAdminLogs(adminLogs)
			require.Len(t, adminLogs, 2)
			for _, log := range adminLogs {
				assert.Equal(t, upstreamContent, log.Content, "log type %d", log.Type)
			}

			clientErr := *tc.err
			clientErr.ReplaceMessage(service.ClientErrorMessage(ctx, &clientErr))
			assert.Equal(t, wantClient, clientErr.ToOpenAIError().Message)
			assert.Equal(t, wantClient, clientErr.ToClaudeError().Message)
		})
	}
}

func TestTaskErrorForClientMasksUpstreamIdentity(t *testing.T) {
	taskErr := &dto.TaskError{Message: "account a.b@hotmail.com is capped in magpie", StatusCode: http.StatusBadGateway}
	service.MapUpstreamTaskErrorForClient(taskErr)
	assert.Equal(t, "account *** is capped in ***", taskErr.Message)
}

func TestUserLogsShowUserAgent(t *testing.T) {
	database, ctx := useRelayErrorLogDatabase(t)
	previousConsumeEnabled := common.LogConsumeEnabled
	common.LogConsumeEnabled = true
	t.Cleanup(func() { common.LogConsumeEnabled = previousConsumeEnabled })
	ctx.Request.Header.Set("User-Agent", "claude-cli/2.1.0 (external, cli)")

	service.RecordRelayErrorLog(ctx, 0, types.NewError(errors.New("no available channel"), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry()), nil)
	model.RecordConsumeLog(ctx, 7, model.RecordConsumeLogParams{ModelName: "claude-test", TokenName: "test-token", TokenId: 11, Group: "default"})

	var stored []model.Log
	require.NoError(t, database.Order("id").Find(&stored).Error)
	require.Len(t, stored, 2)
	userLogs, _, err := model.GetUserLogs(7, model.LogFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, userLogs, 2)
	for _, log := range userLogs {
		other, err := common.StrToMap(log.Other)
		require.NoError(t, err)
		assert.Equal(t, "claude-cli/2.1.0 (external, cli)", other["user_agent"], "log type %d", log.Type)
	}
}

// With error logs off, only a stream the upstream ended without output is
// logged, marked empty_failure, so a refunded request still leaves a row. The
// retried/final split from the branch still applies to it.
func TestEmptyStreamFailureIsLoggedWithErrorLogsOff(t *testing.T) {
	database, ctx := useRelayErrorLogDatabase(t)
	constant.ErrorLogEnabled = false
	emptyStream := &relaycommon.RelayInfo{StreamStatus: relaycommon.NewStreamStatus()}
	emptyStream.StreamStatus.MarkNoEvent("", 0)
	require.True(t, emptyStream.StreamStatus.EndedWithoutEvent())
	upstreamErr := func(message string) *types.NewAPIError {
		return types.NewOpenAIError(errors.New(message), types.ErrorCodeBadResponseStatusCode, http.StatusBadGateway)
	}

	service.RecordRelayErrorLog(ctx, 101, upstreamErr("ordinary failure"), nil)
	service.RecordPolicyFailure(ctx, 102, upstreamErr("empty retried"), service.PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"})
	service.RecordRelayErrorLog(ctx, 102, upstreamErr("empty retried"), emptyStream)
	service.RecordPolicyFailure(ctx, 103, upstreamErr("empty final"), service.PolicyDecision{Action: "stop", Reason: "retry_exhausted", Source: "system"})
	service.RecordRelayErrorLog(ctx, 103, upstreamErr("empty final"), emptyStream)

	var stored []model.Log
	require.NoError(t, database.Order("id").Find(&stored).Error)
	require.Len(t, stored, 2, "the ordinary failure is not logged with error logs off")
	assert.Equal(t, []int{model.LogTypeRetryError, model.LogTypeError}, []int{stored[0].Type, stored[1].Type})
	assert.Equal(t, []int{102, 103}, []int{stored[0].ChannelId, stored[1].ChannelId})

	userLogs, _, err := model.GetUserLogs(7, model.LogFilter{}, 0, 10)
	require.NoError(t, err)
	require.Len(t, userLogs, 1)
	userOther, err := common.StrToMap(userLogs[0].Other)
	require.NoError(t, err)
	assert.Equal(t, true, userOther["empty_failure"])
	assert.Equal(t, float64(http.StatusBadGateway), userOther["status_code"])
}

// respondTaskError answers with a public copy: a 429 becomes the saturation
// notice, upstream identities are masked, network diagnostics become the
// generic text and the client status mapping applies. The caller's error and
// the [REQ-RES] reason keep the upstream text.
func TestRespondTaskErrorAnswersWithAPublicCopy(t *testing.T) {
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name        string
		taskErr     dto.TaskError
		wantStatus  int
		wantMessage func(*gin.Context) string
	}{
		{
			name:        "429 becomes the saturation notice",
			taskErr:     dto.TaskError{Code: "rate_limited", Message: "cap reached for a.b@hotmail.com", StatusCode: http.StatusTooManyRequests},
			wantStatus:  service.TaskClientStatusCode(&dto.TaskError{StatusCode: http.StatusTooManyRequests}),
			wantMessage: func(c *gin.Context) string { return i18n.T(c, i18n.MsgRelayGroupUpstreamSaturated) },
		},
		{
			name:        "upstream identity is masked",
			taskErr:     dto.TaskError{Code: "upstream_error", Message: "account a.b@hotmail.com is capped in magpie", StatusCode: http.StatusBadGateway},
			wantStatus:  service.TaskClientStatusCode(&dto.TaskError{StatusCode: http.StatusBadGateway}),
			wantMessage: func(*gin.Context) string { return "account *** is capped in ***" },
		},
		{
			name:        "network diagnostics become the generic text",
			taskErr:     dto.TaskError{Code: "do_request_failed", Message: "dial tcp: lookup route.private.example: no such host", StatusCode: http.StatusInternalServerError},
			wantStatus:  service.TaskClientStatusCode(&dto.TaskError{StatusCode: http.StatusInternalServerError}),
			wantMessage: func(*gin.Context) string { return common.PublicErrorText("dial tcp: lookup x: no such host") },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/video/generations", nil)
			original := tc.taskErr
			taskErr := tc.taskErr

			respondTaskError(ctx, &taskErr)

			assert.Equal(t, original, taskErr, "the caller's error is not changed")
			assert.Equal(t, tc.wantStatus, recorder.Code)
			var body dto.TaskError
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
			assert.Equal(t, tc.wantMessage(ctx), body.Message)
			assert.Equal(t, original.Code, body.Code)
			assert.NotContains(t, recorder.Body.String(), "hotmail.com")
			assert.NotContains(t, recorder.Body.String(), "route.private.example")
			finalErr, _ := ctx.Get("final_request_error")
			assert.Equal(t, common.LocalLogPreview(original.Message), finalErr)
		})
	}
}
