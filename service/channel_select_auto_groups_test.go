package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChannelSelectAutoGroupsTest(t *testing.T) *gorm.DB {
	t.Helper()

	originalDB := model.DB
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	originalRetryTimes := common.RetryTimes
	originalAutoGroups := setting.AutoGroups2JsonString()
	originalUsableGroups := setting.UserUsableGroups2JSONString()
	originalGroupRatios := ratio_setting.GroupRatio2JSONString()
	originalMaxTokenAutoGroups := setting.GetMaxTokenAutoGroups()

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	model.DB = db
	common.MemoryCacheEnabled = true
	common.RetryTimes = 0

	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`[]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"default":"Default","vip":"VIP"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1,"vip":2}`))
	require.NoError(t, setting.UpdateMaxTokenAutoGroups("2"))

	t.Cleanup(func() {
		model.DB = originalDB
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
		common.RetryTimes = originalRetryTimes
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(originalAutoGroups))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(originalUsableGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(originalGroupRatios))
		require.NoError(t, setting.UpdateMaxTokenAutoGroups(fmt.Sprintf("%d", originalMaxTokenAutoGroups)))

		if originalMemoryCacheEnabled && originalDB != nil &&
			originalDB.Migrator().HasTable(&model.Channel{}) && originalDB.Migrator().HasTable(&model.Ability{}) {
			model.InitChannelCache()
		}
		sqlDB, err := db.DB()
		if err == nil {
			require.NoError(t, sqlDB.Close())
		}
	})

	return db
}

func createChannelSelectAutoGroupsChannel(t *testing.T, db *gorm.DB, id int, group, modelName string) {
	t.Helper()
	priority := int64(0)
	weight := uint(100)
	require.NoError(t, db.Create(&model.Channel{
		Id:       id,
		Type:     constant.ChannelTypeOpenAI,
		Key:      fmt.Sprintf("key-%d", id),
		Status:   common.ChannelStatusEnabled,
		Name:     fmt.Sprintf("channel-%d", id),
		Weight:   &weight,
		Models:   modelName,
		Group:    group,
		Priority: &priority,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{
		Group:     group,
		Model:     modelName,
		ChannelId: id,
		Enabled:   true,
		Priority:  &priority,
		Weight:    weight,
	}).Error)
}

func TestCacheGetRandomSatisfiedChannelUsesTokenAutoGroupsWhenGlobalAutoIsEmpty(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "auto-groups-runtime-model"
	createChannelSelectAutoGroupsChannel(t, db, 2101, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2102, "default", modelName)
	model.InitChannelCache()

	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(ctx, constant.ContextKeyUserGroup, "default")
	common.SetContextKey(ctx, constant.ContextKeyTokenAutoGroups, []string{"vip", "default"})
	common.SetContextKey(ctx, constant.ContextKeyTokenCrossGroupRetry, true)

	retry := 0
	param := &RetryParam{
		Ctx:         ctx,
		TokenGroup:  "auto",
		ModelName:   modelName,
		RequestPath: "/v1/chat/completions",
		Retry:       &retry,
	}

	first, selectedGroup, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, first)
	assert.Equal(t, 2101, first.Id)
	assert.Equal(t, "vip", selectedGroup)
	assert.Equal(t, "vip", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
	assert.Empty(t, setting.GetAutoGroups(), "the selection must not depend on the global Auto list")

	param.IncreaseRetry()
	second, selectedGroup, err := CacheGetRandomSatisfiedChannel(param)
	require.NoError(t, err)
	require.NotNil(t, second)
	assert.Equal(t, 2102, second.Id)
	assert.Equal(t, "default", selectedGroup)
	assert.Equal(t, "default", common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
}

func TestCacheGetRandomSatisfiedChannelLimitsConsecutiveAttemptsPerChannel(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "consecutive-limit-model"
	createChannelSelectAutoGroupsChannel(t, db, 2301, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2302, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2401, "default", modelName)
	model.InitChannelCache()
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name    string
		group   string
		used    []string
		allowed []int
	}{
		{name: "one prior attempt keeps both channels", group: "vip", used: []string{"2301"}, allowed: []int{2301, 2302}},
		{name: "two attempts in a row exclude that channel", group: "vip", used: []string{"2301", "2301"}, allowed: []int{2302}},
		{name: "only the latest run counts", group: "vip", used: []string{"2301", "2301", "2302", "2302"}, allowed: []int{2301}},
		{name: "interleaved attempts keep both channels", group: "vip", used: []string{"2302", "2301"}, allowed: []int{2301, 2302}},
		{name: "a sole channel keeps serving retries", group: "default", used: []string{"2401", "2401"}, allowed: []int{2401}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Equal weights give each channel half the picks, so 50 draws would
			// all miss a wrongly kept channel with probability 2^-50.
			for range 50 {
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Set("use_channel", tt.used)
				retry := len(tt.used)
				channel, _, err := CacheGetRandomSatisfiedChannel(&RetryParam{
					Ctx:        ctx,
					TokenGroup: tt.group,
					ModelName:  modelName,
					Retry:      &retry,
				})
				require.NoError(t, err)
				require.NotNil(t, channel)
				assert.Contains(t, tt.allowed, channel.Id)
			}
		})
	}
}

func TestSelectChannelForRequestHonorsChannelAllowedUserAgents(t *testing.T) {
	db := setupChannelSelectAutoGroupsTest(t)
	const modelName = "user-agent-filter-model"
	createChannelSelectAutoGroupsChannel(t, db, 2501, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2502, "vip", modelName)
	createChannelSelectAutoGroupsChannel(t, db, 2601, "default", modelName)
	claudeOnly := `{"allowed_user_agents":["claude-cli"]}`
	require.NoError(t, db.Model(&model.Channel{}).Where("id IN ?", []int{2501, 2601}).Update("setting", claudeOnly).Error)
	model.InitChannelCache()
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name      string
		group     string
		userAgent string
		allowed   []int
	}{
		{name: "other clients skip the restricted channel", group: "vip", userAgent: "curl/8.5.0", allowed: []int{2502}},
		{name: "a listed client uses the restricted channel", group: "default", userAgent: "claude-cli/2.0.14 (external, cli)", allowed: []int{2601}},
		{name: "matching ignores case", group: "default", userAgent: "Claude-CLI/2.0.14", allowed: []int{2601}},
		{name: "an unlisted client finds no channel", group: "default", userAgent: "curl/8.5.0"},
		{name: "a request without User-Agent finds no channel", group: "default", userAgent: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Equal weights give each vip channel half the picks, so 50 draws
			// would all miss a wrongly admitted channel with probability 2^-50.
			for range 50 {
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
				ctx.Request.Header.Set("User-Agent", tt.userAgent)
				channel, _, selectErr := SelectChannelForRequest(ctx, modelName, &RetryParam{
					Ctx: ctx, TokenGroup: tt.group, ModelName: modelName, Retry: common.GetPointer(0),
				})
				if len(tt.allowed) == 0 {
					require.NotNil(t, selectErr)
					assert.Equal(t, http.StatusServiceUnavailable, selectErr.StatusCode)
					assert.True(t, selectErr.NoAvailableChannel)
					return
				}
				require.Nil(t, selectErr)
				assert.Contains(t, tt.allowed, channel.Id)
			}
		})
	}
}
