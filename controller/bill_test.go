package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUserBillStaysOnTheSessionUser(t *testing.T) {
	restore := mountBillTestDB(t)
	defer restore()
	seedBillUsers(t)

	body := callBill(t, GetUserBill, common.RoleCommonUser, 1, "user_id=2")
	assert.True(t, body.Success)
	assert.Equal(t, int64(10), body.Data.Total.ActualQuota)
	assert.Zero(t, body.Data.UserID)
	assert.Empty(t, body.Data.Username)
}

func TestRootBillReadsTheRequestedUser(t *testing.T) {
	restore := mountBillTestDB(t)
	defer restore()
	seedBillUsers(t)

	for _, role := range []int{common.RoleCommonUser, common.RoleAdminUser} {
		body := callBill(t, GetUserBillForRoot, role, 1, "user_id=2")
		assert.False(t, body.Success)
		assert.Equal(t, "Unauthorized, insufficient privileges", body.Message)
	}

	missing := callBill(t, GetUserBillForRoot, common.RoleRootUser, 1, "")
	assert.False(t, missing.Success)
	assert.Equal(t, "Invalid user ID", missing.Message)

	unknown := callBill(t, GetUserBillForRoot, common.RoleRootUser, 1, "user_id=99")
	assert.False(t, unknown.Success)
	assert.Equal(t, "User does not exist", unknown.Message)

	body := callBill(t, GetUserBillForRoot, common.RoleRootUser, 1, "user_id=2")
	assert.True(t, body.Success)
	assert.Equal(t, 2, body.Data.UserID)
	assert.Equal(t, "viewer", body.Data.Username)
	assert.Equal(t, int64(99), body.Data.Total.ActualQuota)
}

func TestUserBillRejectsARangeLongerThanOneYear(t *testing.T) {
	restore := mountBillTestDB(t)
	defer restore()
	seedBillUsers(t)

	logSetting := operation_setting.GetLogSetting()
	previousRange := logSetting.MaxRangeDays
	logSetting.MaxRangeDays = 800
	t.Cleanup(func() { logSetting.MaxRangeDays = previousRange })

	now := time.Unix(common.GetTimestamp(), 0)
	exact := callBill(t, GetUserBill, common.RoleCommonUser, 1, fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now.AddDate(-1, 0, 0).Unix(), now.Unix()))
	assert.True(t, exact.Success)

	longer := callBill(t, GetUserBill, common.RoleCommonUser, 1, fmt.Sprintf("start_timestamp=%d&end_timestamp=%d", now.AddDate(-1, 0, -1).Unix(), now.Unix()))
	assert.False(t, longer.Success)
	assert.Equal(t, "The time range cannot exceed one year", longer.Message)
}

func mountBillTestDB(t *testing.T) func() {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}, &model.Model{}, &model.Vendor{}))
	previousDB, previousLogDB := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	return func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
	}
}

func seedBillUsers(t *testing.T) {
	t.Helper()
	now := common.GetTimestamp()
	require.NoError(t, model.DB.Create(&model.User{
		Id: 1, Username: "owner", Password: "password12", AffCode: "bill-owner", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
	}).Error)
	require.NoError(t, model.DB.Create(&model.User{
		Id: 2, Username: "viewer", Password: "password12", AffCode: "bill-viewer", Role: common.RoleCommonUser, Status: common.UserStatusEnabled,
	}).Error)
	require.NoError(t, model.DB.Create(&model.Log{
		UserId: 1, CreatedAt: now, Type: model.LogTypeConsume, ModelName: "gpt-4o", Quota: 10, Other: `{"group_ratio":1}`,
	}).Error)
	require.NoError(t, model.DB.Create(&model.Log{
		UserId: 2, CreatedAt: now, Type: model.LogTypeConsume, ModelName: "gpt-4o", Quota: 99, Other: `{"group_ratio":1}`,
	}).Error)
}

type billResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    struct {
		UserID   int    `json:"user_id"`
		Username string `json:"username"`
		Total    struct {
			ActualQuota int64 `json:"actual_quota"`
		} `json:"total"`
	} `json:"data"`
}

func callBill(t *testing.T, handler gin.HandlerFunc, role int, sessionUser int, rawQuery string) billResponse {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/log/bill?"+rawQuery, nil)
	ctx.Set("id", sessionUser)
	ctx.Set("role", role)
	handler(ctx)
	var body billResponse
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
	return body
}
