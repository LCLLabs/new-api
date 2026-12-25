package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A low-balance reminder goes out once, on the charge that takes a wallet or
// subscription balance below the threshold. A balance already below it earns
// nothing more until a top-up lifts it back above the line. The site switch
// and the user's switch both turn reminders off; a user who never chose gets
// them.
func TestQuotaReminderFiresOncePerDrop(t *testing.T) {
	previousEnabled, previousThreshold := common.QuotaRemindEnabled, common.QuotaRemindThreshold
	t.Cleanup(func() {
		common.QuotaRemindEnabled, common.QuotaRemindThreshold = previousEnabled, previousThreshold
	})
	common.QuotaRemindThreshold = 1000
	on, off := true, false
	// changes move the balance from start: negative ones are charges, which
	// may remind; positive ones are top-ups. want holds one entry per charge.
	for _, tc := range []struct {
		name        string
		siteEnabled bool
		setting     dto.UserSetting
		start       int64
		changes     []int64
		want        []bool
	}{
		{
			name:        "never chosen: one reminder per drop, again after a top-up",
			siteEnabled: true,
			start:       1500,
			changes:     []int64{-400, -200, -300, +1500, -1200},
			want:        []bool{false, true, false, true},
		},
		{
			name:        "switched on with its own threshold",
			siteEnabled: true,
			setting:     dto.UserSetting{QuotaWarningEnabled: &on, QuotaWarningThreshold: 5000},
			start:       6000,
			changes:     []int64{-500, -600, -2000},
			want:        []bool{false, true, false},
		},
		{
			name:        "a charge that lands exactly on the threshold does not remind",
			siteEnabled: true,
			start:       1200,
			changes:     []int64{-200, -1},
			want:        []bool{false, true},
		},
		{
			name:        "user switched off",
			siteEnabled: true,
			setting:     dto.UserSetting{QuotaWarningEnabled: &off},
			start:       1500,
			changes:     []int64{-600},
			want:        []bool{false},
		},
		{
			name:    "site switched off",
			setting: dto.UserSetting{QuotaWarningEnabled: &on},
			start:   1500,
			changes: []int64{-600},
			want:    []bool{false},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			common.QuotaRemindEnabled = tc.siteEnabled
			got := make([]bool, 0, len(tc.want))
			balance := tc.start
			for _, change := range tc.changes {
				if change < 0 {
					got = append(got, quotaReminderDue(tc.setting, balance, balance+change))
				}
				balance += change
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

// A notice goes through every selected method in the form that method takes,
// counts once toward the limit, and still reaches the others when one fails.
// WeCom answers HTTP 200 even when it rejects a message, so errcode decides.
func TestNotifyUserSendsThroughEverySelectedMethod(t *testing.T) {
	previousRedis, previousLimit, previousDuration := common.RedisEnabled, constant.NotifyLimitCount, constant.NotificationLimitDurationMinute
	previousClient, previousWorker := httpClient, system_setting.WorkerUrl
	fetch := system_setting.GetFetchSetting()
	previousFetch := *fetch
	t.Cleanup(func() {
		common.RedisEnabled, constant.NotifyLimitCount, constant.NotificationLimitDurationMinute = previousRedis, previousLimit, previousDuration
		httpClient, system_setting.WorkerUrl = previousClient, previousWorker
		*fetch = previousFetch
	})
	common.RedisEnabled, constant.NotifyLimitCount, constant.NotificationLimitDurationMinute = false, 1, 10

	const quotaText = "Your quota is running low. Your remaining quota is $1. Please top up soon."
	for i, tc := range []struct {
		name          string
		types         []string
		legacyType    string
		webhookStatus int
		weComReply    string
		content       string // replaces the low-balance notice when set
		wantWebhook   int
		wantWeCom     []string
		wantErr       string
	}{
		{
			name: "both methods", types: []string{dto.NotifyTypeWebhook, dto.NotifyTypeWeCom},
			webhookStatus: http.StatusOK, weComReply: `{"errcode":0,"errmsg":"ok"}`,
			wantWebhook: 1, wantWeCom: []string{quotaText},
		},
		{
			name: "a failed method does not stop the next", types: []string{dto.NotifyTypeWebhook, dto.NotifyTypeWeCom},
			webhookStatus: http.StatusInternalServerError, weComReply: `{"errcode":0,"errmsg":"ok"}`,
			wantWebhook: 1, wantWeCom: []string{quotaText}, wantErr: "webhook: webhook request failed with status code: 500",
		},
		{
			name: "wecom rejects the message", types: []string{dto.NotifyTypeWeCom},
			weComReply: `{"errcode":93000,"errmsg":"invalid webhook url"}`,
			wantWeCom:  []string{quotaText}, wantErr: "errcode=93000",
		},
		{
			name: "settings saved with a single method", legacyType: dto.NotifyTypeWebhook,
			webhookStatus: http.StatusOK, wantWebhook: 1,
		},
		{
			name: "a long wecom line continues in the next message on a character boundary", types: []string{dto.NotifyTypeWeCom},
			weComReply: `{"errcode":0}`, content: strings.Repeat("渠", 1000),
			// "Notice\n" takes 7 of the 2048 bytes, which leaves room for 680 characters.
			wantWeCom: []string{"Notice\n" + strings.Repeat("渠", 680), strings.Repeat("渠", 320)},
		},
		{
			name: "a long wecom notice breaks between lines", types: []string{dto.NotifyTypeWeCom},
			weComReply: `{"errcode":0}`, content: strings.Repeat("a", 1500) + "\n" + strings.Repeat("b", 1500),
			wantWeCom: []string{"Notice\n" + strings.Repeat("a", 1500), strings.Repeat("b", 1500)},
		},
		{
			name: "a wecom notice past the message cap is cut", types: []string{dto.NotifyTypeWeCom},
			weComReply: `{"errcode":0}`, content: "Notice" + strings.Repeat("a", 20000),
			wantWeCom: []string{
				"Notice" + strings.Repeat("a", 2042), strings.Repeat("a", 2048), strings.Repeat("a", 2048),
				strings.Repeat("a", 2048), strings.Repeat("a", 2045) + "...",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			webhookCalls := 0
			var weComTexts []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/webhook" {
					webhookCalls++
					w.WriteHeader(tc.webhookStatus)
					return
				}
				var message struct {
					MsgType string `json:"msgtype"`
					Text    struct {
						Content string `json:"content"`
					} `json:"text"`
				}
				if assert.NoError(t, common.DecodeJson(r.Body, &message)) {
					assert.Equal(t, "text", message.MsgType)
					weComTexts = append(weComTexts, message.Text.Content)
				}
				_, _ = w.Write([]byte(tc.weComReply))
			}))
			defer server.Close()
			httpClient, system_setting.WorkerUrl = server.Client(), ""
			fetch.EnableSSRFProtection = false

			setting := dto.UserSetting{
				NotifyType: tc.legacyType, NotifyTypes: tc.types,
				WebhookUrl: server.URL + "/webhook", WeComWebhookUrl: server.URL + "/wecom?key=robot-key",
			}
			userId := 910000 + i
			notifyLimitStore.Delete(fmt.Sprintf("%d:%s", userId, dto.NotifyTypeQuotaExceed))
			err := NotifyUser(userId, "", setting, dto.NotifyTypeQuotaExceed, func(method string) dto.Notify {
				if tc.content != "" {
					return dto.NewNotify(dto.NotifyTypeQuotaExceed, "Notice", tc.content, nil)
				}
				content, values := quotaNotifyContent("en", method, "Your quota is running low", "$1")
				return dto.NewNotify(dto.NotifyTypeQuotaExceed, "Your quota is running low", content, values)
			})

			if tc.wantErr == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tc.wantErr)
			}
			assert.Equal(t, tc.wantWebhook, webhookCalls)
			assert.Equal(t, tc.wantWeCom, weComTexts)
		})
	}
}

// A low-balance reminder that could not go out releases the reminder mark so
// the next charge tries again. One stopped by the notification limit keeps
// the mark, or every later charge would retry and count against the limit.
func TestFailedQuotaReminderReleasesItsMarkUnlessLimited(t *testing.T) {
	previousRedis, previousLimit, previousDuration := common.RedisEnabled, constant.NotifyLimitCount, constant.NotificationLimitDurationMinute
	previousEnabled, previousThreshold := common.QuotaRemindEnabled, common.QuotaRemindThreshold
	previousClient, previousWorker, previousDB := httpClient, system_setting.WorkerUrl, model.DB
	fetch := system_setting.GetFetchSetting()
	previousFetch := *fetch
	t.Cleanup(func() {
		common.RedisEnabled, constant.NotifyLimitCount, constant.NotificationLimitDurationMinute = previousRedis, previousLimit, previousDuration
		common.QuotaRemindEnabled, common.QuotaRemindThreshold = previousEnabled, previousThreshold
		httpClient, system_setting.WorkerUrl, model.DB = previousClient, previousWorker, previousDB
		*fetch = previousFetch
	})
	common.RedisEnabled, constant.NotificationLimitDurationMinute = false, 10
	common.QuotaRemindEnabled, common.QuotaRemindThreshold = true, 1000
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(&model.User{}))
	model.DB = database

	webhookCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhookCalls++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	httpClient, system_setting.WorkerUrl = server.Client(), ""
	fetch.EnableSSRFProtection = false
	// The in-memory limiter starts a long-lived pool worker on first use; start
	// it now so waiting for the reminder's worker below is exact.
	cleanupOnce.Do(startCleanupTask)

	for i, tc := range []struct {
		name        string
		limit       int
		wantCalls   int
		wantRemarks bool // whether the mark was released for the next drop
	}{
		{name: "delivery failure releases the mark", limit: 10, wantCalls: 2, wantRemarks: true},
		{name: "notification limit keeps the mark", limit: 0, wantCalls: 0, wantRemarks: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			constant.NotifyLimitCount = tc.limit
			webhookCalls = 0
			userId := 920000 + i
			require.NoError(t, database.Create(&model.User{Id: userId, Username: fmt.Sprintf("reminder-%d", i), AffCode: fmt.Sprintf("reminder-%d", i), Quota: 500}).Error)
			require.NoError(t, model.ClearWalletQuotaReminder(userId))
			notifyLimitStore.Delete(fmt.Sprintf("%d:%s", userId, dto.NotifyTypeQuotaExceed))
			relayInfo := &relaycommon.RelayInfo{UserId: userId, UserSetting: dto.UserSetting{
				NotifyTypes: []string{dto.NotifyTypeWebhook}, WebhookUrl: server.URL + "/webhook",
			}}

			for range 2 {
				// Other tests may leave long-lived pool workers; wait for this one only.
				idle := gopool.WorkerCount()
				checkAndSendQuotaNotify(relayInfo)
				require.Eventually(t, func() bool { return gopool.WorkerCount() <= idle }, 5*time.Second, 10*time.Millisecond)
			}

			assert.Equal(t, tc.wantCalls, webhookCalls)
			released, err := model.ClaimWalletQuotaReminder(userId, true)
			require.NoError(t, err)
			assert.Equal(t, tc.wantRemarks, released)
		})
	}
}

// Mail is HTML: plain-text notices keep their lines, and markup quoted from an
// upstream error stays text. The low-balance notice keeps its own link.
func TestNotifyEmailEscapesPlainTextNotices(t *testing.T) {
	plain := dto.NewNotify(dto.NotifyTypeChannelStatus, "Notice", "1. Reason: <html><!-- 502\n2. Reason: invalid key", nil)
	assert.Equal(t, "1. Reason: &lt;html&gt;&lt;!-- 502<br/>2. Reason: invalid key", notifyEmailHTML(plain))
	quota := dto.NewNotify(dto.NotifyTypeQuotaExceed, "Notice", "Low<br/><a href='https://example.com'>Top up</a>", nil)
	assert.Equal(t, "Low<br/><a href='https://example.com'>Top up</a>", notifyEmailHTML(quota))
}

// Channel notices go to every enabled administrator whose channel switch is
// on, in that administrator's saved language. Until an administrator chooses,
// root receives them and other administrators do not; other users never do.
// Status changes that wait together share one notice, each with its own reason.
func TestChannelNoticesFollowEachAdministratorsSwitch(t *testing.T) {
	previousDB := model.DB
	previousCache, previousRedis := common.MemoryCacheEnabled, common.RedisEnabled
	previousNotifyLimit := constant.NotifyLimitCount
	previousClient, previousWorker := httpClient, system_setting.WorkerUrl
	fetch := system_setting.GetFetchSetting()
	previousFetch := *fetch
	t.Cleanup(func() {
		model.DB = previousDB
		common.MemoryCacheEnabled, common.RedisEnabled = previousCache, previousRedis
		constant.NotifyLimitCount = previousNotifyLimit
		httpClient, system_setting.WorkerUrl = previousClient, previousWorker
		*fetch = previousFetch
	})
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, database.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.User{}))
	model.DB = database
	common.MemoryCacheEnabled, common.RedisEnabled = false, false
	constant.NotifyLimitCount = 100
	channelNotices.Lock()
	channelNotices.pending = nil
	channelNotices.Unlock()

	var mutex sync.Mutex
	received := map[string][]string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload WebhookPayload
		if err := common.DecodeJson(r.Body, &payload); err == nil {
			mutex.Lock()
			recipient := strings.TrimPrefix(r.URL.Path, "/")
			notice := payload.Type + " " + payload.Title
			if payload.Type == dto.NotifyTypeChannelStatus {
				notice += "\n" + payload.Content
			}
			received[recipient] = append(received[recipient], notice)
			mutex.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)
	httpClient, system_setting.WorkerUrl = server.Client(), ""
	fetch.EnableSSRFProtection = false

	on, off := true, false
	for _, user := range []struct {
		name     string
		role     int
		status   int
		receives *bool
		language string
	}{
		{"root-never-chose", common.RoleRootUser, common.UserStatusEnabled, nil, ""},
		{"root-turned-off", common.RoleRootUser, common.UserStatusEnabled, &off, ""},
		{"admin-never-chose", common.RoleAdminUser, common.UserStatusEnabled, nil, ""},
		{"admin-turned-on", common.RoleAdminUser, common.UserStatusEnabled, &on, "zhCN"},
		{"disabled-admin-turned-on", common.RoleAdminUser, common.UserStatusDisabled, &on, ""},
		{"user-with-switch-stored-on", common.RoleCommonUser, common.UserStatusEnabled, &on, ""},
	} {
		setting, err := common.Marshal(dto.UserSetting{
			NotifyType:           dto.NotifyTypeWebhook,
			WebhookUrl:           server.URL + "/" + user.name,
			ChannelNotifyEnabled: user.receives,
			Language:             user.language,
		})
		require.NoError(t, err)
		require.NoError(t, database.Create(&model.User{Username: user.name, Role: user.role, Status: user.status, Setting: string(setting), AffCode: user.name}).Error)
	}
	channel := &model.Channel{Name: "notice-review", Key: "fixture-key", Type: 1, Status: common.ChannelStatusEnabled, Group: "default", Models: "test-model"}
	require.NoError(t, channel.Insert())

	other := &model.Channel{Name: "other", Key: "other-key", Type: 1, Status: common.ChannelStatusEnabled, Group: "default", Models: "test-model"}
	require.NoError(t, other.Insert())

	DisableChannel(types.ChannelError{ChannelId: channel.Id, ChannelName: channel.Name, AutoBan: true}, "upstream failed")
	assert.Empty(t, received, "a status change waits for others")
	FlushChannelNotices()
	EnableChannel(channel.Id, "", channel.Name)
	DisableChannel(types.ChannelError{ChannelId: other.Id, ChannelName: other.Name, AutoBan: true}, "invalid\n key "+strings.Repeat("x", 300))
	FlushChannelNotices()
	FlushChannelNotices()
	NotifyChannelWatchers(dto.NotifyTypeChannelTest, func(lang string) (string, string) {
		return i18n.Translate(lang, i18n.MsgChannelTestCompletedSubject), i18n.Translate(lang, i18n.MsgChannelTestCompletedContent)
	})

	disabledType := formatNotifyType(channel.Id, common.ChannelStatusAutoDisabled)
	longReason := "invalid key " + strings.Repeat("x", 188) + "..."
	assert.Equal(t, map[string][]string{
		"root-never-chose": {
			fmt.Sprintf(`%s Channel "notice-review" (#%d) has been disabled`, disabledType, channel.Id),
			fmt.Sprintf("channel_status Channel status changes (2)\n1. Channel \"notice-review\" (#%d) has been enabled\n2. Channel \"other\" (#%d) has been disabled. Reason: %s", channel.Id, other.Id, longReason),
			"channel_test Channel test completed",
		},
		"admin-turned-on": {
			fmt.Sprintf("%s 通道「notice-review」（#%d）已被禁用", disabledType, channel.Id),
			fmt.Sprintf("channel_status 通道状态变更（2 条）\n1. 通道「notice-review」（#%d）已被启用\n2. 通道「other」（#%d）已被禁用，原因：%s", channel.Id, other.Id, longReason),
			"channel_test 通道测试完成",
		},
	}, received)
}
