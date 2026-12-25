package service

import (
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
)

// DecideRelayRetry is the single retry decision for relay attempts. The reason
// is recorded in the request policy decision events of the log details.
func DecideRelayRetry(c *gin.Context, err *types.NewAPIError, retryTimes int) PolicyDecision {
	if err == nil {
		return PolicyDecision{Action: "stop", Reason: "request_completed", Source: "system"}
	}
	if ShouldSkipRetryAfterChannelAffinityFailure(c) {
		source := RequestPolicy(c).SessionModeSource
		if source == "" {
			source = "session_rule"
		}
		return PolicyDecision{Action: "stop", Reason: "strict_session", Source: source}
	}
	if GetChannelConstraints(c).SuppressesRetry() {
		return PolicyDecision{Action: "stop", Reason: "pinned_channel", Source: "channel_constraint"}
	}
	if types.IsChannelError(err) {
		return PolicyDecision{Action: "retry", Reason: "channel_error", Source: "system"}
	}
	if types.IsSkipRetryError(err) {
		return PolicyDecision{Action: "stop", Reason: "non_retryable_error", Source: "system"}
	}
	if retryTimes <= 0 {
		return PolicyDecision{Action: "stop", Reason: "attempt_budget_exhausted", Source: "global"}
	}
	code := err.StatusCode
	if code >= 200 && code < 300 {
		return PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}
	}
	if code < 100 || code > 599 {
		return PolicyDecision{Action: "retry", Reason: "unrecognized_status", Source: "system"}
	}
	if operation_setting.IsAlwaysSkipRetryCode(err.GetErrorCode()) || operation_setting.IsAlwaysSkipRetryStatusCode(code) {
		return PolicyDecision{Action: "stop", Reason: "system_retry_exclusion", Source: "system"}
	}
	if operation_setting.ShouldRetryByStatusCode(code) {
		return PolicyDecision{Action: "retry", Reason: "retry_status_matched", Source: "global"}
	}
	return PolicyDecision{Action: "stop", Reason: "status_not_retryable", Source: "global"}
}

func ShouldRetryRelayError(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	return DecideRelayRetry(c, openaiErr, retryTimes).Action == "retry"
}

func ProcessChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) {
	if err == nil {
		return
	}
	upstreamURLs := common.UpstreamAddresses(c)
	logger.LogError(c, common.LogText("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.MaskSensitiveErrorWithStatusCode(upstreamURLs...))))
	if ShouldDisableChannel(err) && channelError.AutoBan {
		reason := err.MaskSensitiveErrorWithStatusCode(upstreamURLs...)
		gopool.Go(func() {
			DisableChannel(channelError, reason)
		})
	}

	RecordRelayErrorLog(c, channelError.ChannelId, err, relayInfo)
}

// relayErrorLogState tells which error logs the request being relayed wrote:
// retried for an attempt only administrators see, visible for one its user
// sees.
type relayErrorLogState struct {
	retried bool
	visible bool
}

const relayErrorLogStateKey = "relay_error_log_state"

func relayErrorLogs(c *gin.Context) *relayErrorLogState {
	if value, ok := c.Get(relayErrorLogStateKey); ok {
		return value.(*relayErrorLogState)
	}
	state := &relayErrorLogState{}
	c.Set(relayErrorLogStateKey, state)
	return state
}

// ResetRelayErrorLogs starts a new request on a connection that relays
// several, such as a Responses WebSocket, for RecordFinalRelayErrorLog.
func ResetRelayErrorLogs(c *gin.Context) {
	c.Set(relayErrorLogStateKey, &relayErrorLogState{})
}

const relayErrorLogClientStatusKey = "relay_error_log_client_status"

// UseClientStatusInErrorLogs is for request paths that rewrite the status code
// of a failure with MapUpstreamErrorForClient or MapUpstreamTaskErrorForClient
// before they answer. The error logs a user sees then show the status code the
// client received, and administrators also get the upstream status code.
func UseClientStatusInErrorLogs(c *gin.Context) {
	c.Set(relayErrorLogClientStatusKey, true)
}

// RecordRelayErrorLog writes the error log of a failed relay request when
// error logs are on, and always for a stream the upstream ended without
// output. channelId is 0 for a request that reached no channel.
// An attempt that is retried is logged as model.LogTypeRetryError, which only
// administrators see.
func RecordRelayErrorLog(c *gin.Context, channelId int, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo) {
	// The retry loops record the retry decision for a failed attempt
	// (RecordPolicyFailure) before they write its error log, so the last
	// policy event tells whether another attempt follows this one.
	logType := model.LogTypeError
	if events := RequestPolicy(c).Events(); len(events) > 0 && events[len(events)-1].Decision.Action == "retry" {
		logType = model.LogTypeRetryError
	}
	clientStatusCode := err.StatusCode
	if c.GetBool(relayErrorLogClientStatusKey) {
		clientStatusCode = ClientStatusCode(err)
	}
	recordRelayErrorLog(c, logType, channelId, err, relayInfo, clientStatusCode)
}

// RecordFinalRelayErrorLog gives a failed request an error log its user sees
// when every error log it wrote was a retried attempt. A retry decision does
// not promise another attempt: the next one can find no channel, fail before
// it reaches the upstream, or exceed the attempt limit. Requests that wrote no
// retried attempt keep their logging unchanged. clientStatusCode is the status
// code the client receives for err; 0 means the client receives err's own.
func RecordFinalRelayErrorLog(c *gin.Context, channelId int, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo, clientStatusCode int) {
	if err == nil {
		return
	}
	state := relayErrorLogs(c)
	if !state.retried || state.visible {
		return
	}
	recordRelayErrorLog(c, model.LogTypeError, channelId, err, relayInfo, clientStatusCode)
}

// recordRelayErrorLog writes one error log. A model.LogTypeError row, which
// its user sees, shows clientStatusCode; a retried attempt, which only
// administrators see, shows the upstream status code.
func recordRelayErrorLog(c *gin.Context, logType int, channelId int, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo, clientStatusCode int) {
	// A stream the upstream ended without output leaves no consume log once
	// it is refunded, so it is logged even with error logs off.
	emptyFailure := relayInfo != nil && relayInfo.StreamStatus.EndedWithoutEvent()
	if (!constant.ErrorLogEnabled && !emptyFailure) || !types.IsRecordErrorLog(err) {
		return
	}
	state := relayErrorLogs(c)
	if logType == model.LogTypeRetryError {
		state.retried = true
	} else {
		state.visible = true
	}
	userId := c.GetInt("id")
	tokenName := c.GetString("token_name")
	modelName := c.GetString("original_model")
	tokenId := c.GetInt("token_id")
	userGroup := c.GetString("group")
	other := model.NewLogOther()
	if c.Request != nil && c.Request.URL != nil {
		other.SetPublic("request_path", c.Request.URL.Path)
	}
	other.SetPublic("error_type", err.GetErrorType())
	other.SetPublic("error_code", err.GetErrorCode())
	if emptyFailure {
		other.SetPublic("empty_failure", true)
	}
	AppendRelayLogAdminInfo(c, relayInfo, other)
	appendRequestPluginRecord(relayInfo, other)
	AppendResponseModelLogInfo(relayInfo, other)
	AppendTaskPluginContextAuditInfo(c, other)
	statusCode := err.StatusCode
	if logType == model.LogTypeError && clientStatusCode != 0 && clientStatusCode != err.StatusCode {
		statusCode = clientStatusCode
		other.SetAdmin("upstream_status_code", err.StatusCode)
	}
	other.SetPublic("status_code", statusCode)
	upstreamURLs := common.UpstreamAddresses(c)
	content := errorLogContent(statusCode, err.MaskSensitiveError(upstreamURLs...))
	if logType == model.LogTypeError {
		// The user sees the message the client received. Administrators see
		// the upstream text, which the admin log queries restore from
		// admin_info.
		if userContent := errorLogContent(statusCode, ClientErrorMessage(c, err, upstreamURLs...)); userContent != content {
			other.SetAdmin(model.LogAdminUpstreamContentKey, content)
			content = userContent
		}
	}
	startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
	if startTime.IsZero() {
		startTime = time.Now()
	}
	useTimeSeconds := int(time.Since(startTime).Seconds())
	model.RecordErrorLog(c, logType, userId, channelId, modelName, tokenName, content, tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
}

// errorLogContent is the content of an error log: the error message after
// the status code.
func errorLogContent(statusCode int, message string) string {
	if statusCode == 0 {
		return message
	}
	if message == "" {
		return fmt.Sprintf("status_code=%d", statusCode)
	}
	return fmt.Sprintf("status_code=%d, %s", statusCode, message)
}
