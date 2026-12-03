package controller

import (
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type userBillView struct {
	UserID   int    `json:"user_id"`
	Username string `json:"username"`
	model.UserBill
}

// GetUserBill aggregates the caller's consume and refund logs into a statement.
// A user_id query is ignored so this route cannot be pointed at another user.
func GetUserBill(c *gin.Context) {
	writeUserBill(c, c.GetInt("id"), "")
}

// GetUserBillForRoot aggregates one user's bill for a super administrator.
func GetUserBillForRoot(c *gin.Context) {
	if c.GetInt("role") < common.RoleRootUser {
		common.ApiErrorT(c, "Unauthorized, insufficient privileges")
		return
	}
	userID, err := strconv.Atoi(c.Query("user_id"))
	if err != nil || userID <= 0 {
		common.ApiErrorT(c, "Invalid user ID")
		return
	}
	user, err := model.GetUserById(userID, false)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			common.ApiErrorT(c, "User does not exist")
			return
		}
		common.SysError(common.LogText("failed to load bill user: %s", err.Error()))
		common.ApiErrorT(c, "Failed to load the bill")
		return
	}
	writeUserBill(c, user.Id, user.Username)
}

func writeUserBill(c *gin.Context, userID int, username string) {
	start, end, err := billTimeRange(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	filter, err := billFilterFromQuery(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	bill, err := model.QueryUserBill(c.Request.Context(), userID, start, end, filter)
	if err != nil {
		common.SysError(common.LogText("failed to query user bill: %s", err.Error()))
		common.ApiErrorT(c, "Failed to load the bill")
		return
	}
	if username == "" {
		common.ApiSuccess(c, bill)
		return
	}
	common.ApiSuccess(c, userBillView{
		UserID:   userID,
		Username: username,
		UserBill: bill,
	})
}

func billTimeRange(c *gin.Context) (int64, int64, error) {
	start, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	end, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	start, err := limitLogTimeRange(start, end)
	if err != nil {
		return 0, 0, err
	}
	if end == 0 || end > common.GetTimestamp() {
		end = common.GetTimestamp()
	}
	if time.Unix(end, 0).After(time.Unix(start, 0).AddDate(1, 0, 0)) {
		return 0, 0, common.NewMessage("The time range cannot exceed one year")
	}
	return start, end, nil
}

func billFilterFromQuery(c *gin.Context) (model.BillFilter, error) {
	filter := model.BillFilter{
		ModelName: c.Query("model_name"),
		TokenName: c.Query("token_name"),
		Group:     c.Query("group"),
	}
	rawVendor := c.Query("vendor_id")
	if rawVendor == "" {
		return filter, nil
	}
	vendorID, err := strconv.Atoi(rawVendor)
	if err != nil || vendorID < 0 {
		return filter, common.NewMessage("Invalid vendor")
	}
	filter.VendorID = &vendorID
	return filter, nil
}
