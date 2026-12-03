package model

import (
	"context"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBuildUserBillGroupsRatioUsageAndRefunds(t *testing.T) {
	vendors := map[string]billVendorRef{
		"claude-sonnet": {ID: 7, Name: "Anthropic", Icon: "Claude"},
	}
	bill := BuildUserBill([]BillSource{
		{
			Type:             LogTypeConsume,
			ModelName:        "claude-sonnet",
			TokenName:        "trial",
			TokenID:          3,
			Group:            "default",
			Quota:            500000,
			PromptTokens:     1500,
			CompletionTokens: 20,
			Other:            `{"group_ratio":1,"user_group_ratio":0.5,"cache_tokens":200,"cache_creation_tokens_5m":300,"cache_write_tokens":300,"input_tokens_total":1500}`,
		},
		{
			Type:      LogTypeConsume,
			ModelName: "claude-sonnet",
			TokenName: "trial",
			TokenID:   3,
			Group:     "default",
			Quota:     500000,
			Other:     `{"group_ratio":1,"user_group_ratio":0.5}`,
		},
		{
			Type:      LogTypeRefund,
			Quota:     100000,
			ModelName: "",
		},
		{
			Type:  LogTypeTopup,
			Quota: 999,
		},
	}, vendors, BillFilter{})

	assert.Nil(t, bill.Total.Discount)
	assert.Nil(t, bill.Total.ListQuota)
	assert.Equal(t, int64(900000), bill.Total.ActualQuota)
	assert.Equal(t, 2, bill.Total.RequestCount)
	assert.Equal(t, int64(1000), bill.Total.UncachedInput)
	assert.Equal(t, int64(200), bill.Total.CacheRead)
	assert.Equal(t, int64(300), bill.Total.CacheWrite5m)
	assert.Equal(t, int64(0), bill.Total.CacheWrite30m)
	assert.Equal(t, int64(0), bill.Total.CacheWrite12h)
	assert.Equal(t, int64(0), bill.Total.CacheWriteOther)
	assert.Equal(t, int64(20), bill.Total.OutputTokens)

	require.Len(t, bill.Rows, 2)
	assert.Equal(t, "claude-sonnet", bill.Rows[0].ModelName)
	assert.Equal(t, "Anthropic", bill.Rows[0].VendorName)
	assert.True(t, bill.Rows[1].Adjustment)
	assert.Equal(t, int64(-100000), bill.Rows[1].ActualQuota)

	require.Len(t, bill.Vendors, 1)
	assert.Equal(t, int64(1000000), bill.Vendors[0].ActualQuota)
	require.NotNil(t, bill.Vendors[0].Discount)
	assert.InDelta(t, 0.5, *bill.Vendors[0].Discount, 0.000001)
	require.NotNil(t, bill.Vendors[0].ListQuota)
	assert.Equal(t, int64(2000000), *bill.Vendors[0].ListQuota)
	assert.Equal(t, []string{"claude-sonnet"}, bill.Facets.Models)
	assert.Equal(t, []string{"trial"}, bill.Facets.Tokens)
	assert.Equal(t, []string{"default"}, bill.Facets.Groups)
}

func TestBuildUserBillSumsListPriceWhenDiscountsDiffer(t *testing.T) {
	bill := BuildUserBill([]BillSource{
		{Type: LogTypeConsume, ModelName: "m", TokenName: "a", Group: "g", Quota: 100, Other: `{"group_ratio":1}`},
		{Type: LogTypeConsume, ModelName: "m", TokenName: "a", Group: "g", Quota: 100, Other: `{"group_ratio":0.5}`},
	}, nil, BillFilter{})

	require.Len(t, bill.Rows, 2)
	assert.InDelta(t, 0.5, *bill.Rows[0].Discount, 0.000001)
	assert.Equal(t, int64(200), *bill.Rows[0].ListQuota)
	assert.InDelta(t, 1, *bill.Rows[1].Discount, 0.000001)
	assert.Equal(t, int64(100), *bill.Rows[1].ListQuota)
	require.NotNil(t, bill.Total.ListQuota)
	assert.Equal(t, int64(300), *bill.Total.ListQuota)
	assert.Nil(t, bill.Total.Discount)
	assert.False(t, bill.Total.Dynamic)
	assert.Equal(t, int64(200), bill.Total.ActualQuota)
}

func TestBuildUserBillPricesTieredExprFromGroupRatioOnly(t *testing.T) {
	bill := BuildUserBill([]BillSource{
		{
			Type:      LogTypeConsume,
			ModelName: "m",
			Quota:     80,
			Other:     `{"group_ratio":0.8,"user_group_ratio":-1,"billing_mode":"tiered_expr"}`,
		},
		{
			Type:      LogTypeRefund,
			ModelName: "m",
			Quota:     40,
			Other:     `{"group_ratio":0.8,"user_group_ratio":0.8,"billing_mode":"tiered_expr"}`,
		},
	}, nil, BillFilter{})

	assert.Equal(t, int64(40), bill.Total.ActualQuota)
	require.NotNil(t, bill.Total.ListQuota)
	assert.Equal(t, int64(50), *bill.Total.ListQuota)
	require.NotNil(t, bill.Total.Discount)
	assert.InDelta(t, 0.8, *bill.Total.Discount, 0.000001)
	assert.True(t, bill.Total.Dynamic)
}

func TestBuildUserBillIgnoresNegativeSentinelOnRatioBilling(t *testing.T) {
	bill := BuildUserBill([]BillSource{{
		Type: LogTypeConsume, ModelName: "m", Quota: 80,
		Other: `{"group_ratio":0.8,"user_group_ratio":-1,"model_price":0.02}`,
	}}, nil, BillFilter{})

	assert.Equal(t, int64(80), bill.Total.ActualQuota)
	require.NotNil(t, bill.Total.ListQuota)
	assert.Equal(t, int64(100), *bill.Total.ListQuota)
	require.NotNil(t, bill.Total.Discount)
	assert.InDelta(t, 0.8, *bill.Total.Discount, 0.000001)
	assert.False(t, bill.Total.Dynamic)
}

func TestBuildUserBillLeavesPriceBlankForInvalidRatio(t *testing.T) {
	cases := []string{
		`{"group_ratio":0,"billing_mode":"tiered_expr"}`,
		`{"group_ratio":-1}`,
		`{"group_ratio":1,"user_group_ratio":0}`,
		`{"group_ratio":1,"user_group_ratio":-2}`,
		`{}`,
	}
	for _, other := range cases {
		bill := BuildUserBill([]BillSource{{
			Type: LogTypeConsume, ModelName: "m", Quota: 80, Other: other,
		}}, nil, BillFilter{})
		assert.Nil(t, bill.Total.Discount, other)
		assert.Nil(t, bill.Total.ListQuota, other)
		assert.Equal(t, int64(80), bill.Total.ActualQuota, other)
	}
}

func TestBuildUserBillSplitsCacheWrites(t *testing.T) {
	cases := []struct {
		name     string
		other    string
		write5m  int64
		write30m int64
		write1h  int64
		write12h int64
		otherW   int64
		uncached int64
	}{
		{
			name:     "labeled durations stay separate and the remainder stays unlabeled",
			other:    `{"group_ratio":1,"cache_tokens":100,"cache_creation_tokens_5m":50,"cache_creation_tokens_1h":20,"cache_creation_tokens_12h":10,"cache_write_tokens":90}`,
			write5m:  50,
			write1h:  20,
			write12h: 10,
			otherW:   10,
			uncached: 810,
		},
		{
			name:     "openai 30-minute writes are the remainder of a 12-hour write",
			other:    `{"group_ratio":1,"cache_creation_tokens":7000,"cache_write_tokens":7000,"cache_creation_tokens_12h":4000}`,
			write30m: 3000,
			write12h: 4000,
		},
		{
			name:   "a write without a 12-hour part stays unlabeled",
			other:  `{"group_ratio":1,"cache_creation_tokens":3000,"cache_write_tokens":3000}`,
			otherW: 3000,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bill := BuildUserBill([]BillSource{{
				Type:         LogTypeConsume,
				ModelName:    "m",
				PromptTokens: 1000,
				Other:        tc.other,
			}}, nil, BillFilter{})
			assert.Equal(t, tc.write5m, bill.Total.CacheWrite5m)
			assert.Equal(t, tc.write30m, bill.Total.CacheWrite30m)
			assert.Equal(t, tc.write1h, bill.Total.CacheWrite1h)
			assert.Equal(t, tc.write12h, bill.Total.CacheWrite12h)
			assert.Equal(t, tc.otherW, bill.Total.CacheWriteOther)
			assert.Equal(t, tc.uncached, bill.Total.UncachedInput)
		})
	}
}

func TestBuildUserBillFiltersVendorWithoutHidingFacets(t *testing.T) {
	vendors := map[string]billVendorRef{
		"a": {ID: 1, Name: "Anthropic"},
		"b": {ID: 2, Name: "OpenAI"},
	}
	vendorID := 2
	bill := BuildUserBill([]BillSource{
		{Type: LogTypeConsume, ModelName: "a", TokenName: "one", Group: "g", Quota: 10, Other: `{"group_ratio":1}`},
		{Type: LogTypeConsume, ModelName: "b", TokenName: "two", Group: "h", Quota: 30, Other: `{"group_ratio":1}`},
	}, vendors, BillFilter{VendorID: &vendorID})

	require.Len(t, bill.Rows, 1)
	assert.Equal(t, "b", bill.Rows[0].ModelName)
	assert.Equal(t, int64(30), bill.Total.ActualQuota)
	assert.Equal(t, []string{"a", "b"}, bill.Facets.Models)
	require.Len(t, bill.Facets.Vendors, 2)
}

func TestQueryUserBillReadsStoredLogs(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	previousDB, previousLogDB := DB, LOG_DB
	DB, LOG_DB = db, db
	initCol()
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		initCol()
	})
	require.NoError(t, db.AutoMigrate(&Log{}, &Model{}, &Vendor{}, &Token{}))

	vendor := &Vendor{Name: "Anthropic", Icon: "Claude", Status: 1}
	require.NoError(t, db.Create(vendor).Error)
	require.NoError(t, db.Create(&Model{ModelName: "claude-sonnet", VendorID: vendor.Id}).Error)
	require.NoError(t, db.Create(&Log{
		UserId:           4,
		CreatedAt:        1_700_000_000,
		Type:             LogTypeConsume,
		ModelName:        "claude-sonnet",
		TokenName:        "trial",
		TokenId:          9,
		Group:            "default",
		Quota:            250000,
		PromptTokens:     40,
		CompletionTokens: 5,
		Other:            `{"group_ratio":1,"user_group_ratio":1,"cache_tokens":10}`,
	}).Error)
	require.NoError(t, db.Create(&Log{
		UserId:    4,
		CreatedAt: 1_700_000_100,
		Type:      LogTypeRefund,
		Quota:     50000,
	}).Error)
	require.NoError(t, db.Create(&Log{
		UserId:    8,
		CreatedAt: 1_700_000_000,
		Type:      LogTypeConsume,
		ModelName: "claude-sonnet",
		Quota:     999,
		Other:     `{"group_ratio":1}`,
	}).Error)

	bill, err := QueryUserBill(context.Background(), 4, 1_700_000_000, 1_700_000_100, BillFilter{})
	require.NoError(t, err)
	assert.Equal(t, int64(200000), bill.Total.ActualQuota)
	assert.Equal(t, 1, bill.Total.RequestCount)
	assert.Equal(t, int64(30), bill.Total.UncachedInput)
	require.Len(t, bill.Rows, 2)
	assert.Equal(t, "Anthropic", bill.Rows[0].VendorName)
	assert.Equal(t, "Claude", bill.Rows[0].VendorIcon)
	assert.Equal(t, "trial", bill.Rows[0].TokenName)
	assert.True(t, bill.Rows[1].Adjustment)
}

func TestBuildUserBillGroupsRenamedTokenByID(t *testing.T) {
	ratio := `{"group_ratio":1}`
	bill := BuildUserBill([]BillSource{
		{ID: 1, CreatedAt: 10, Type: LogTypeConsume, ModelName: "alpha", TokenName: "old", TokenID: 5, Group: "g", Quota: 10, Other: ratio},
		{ID: 2, CreatedAt: 20, Type: LogTypeConsume, ModelName: "beta", TokenName: "mid", TokenID: 5, Group: "g", Quota: 20, Other: ratio},
		{ID: 3, CreatedAt: 30, Type: LogTypeConsume, ModelName: "alpha", TokenName: "new", TokenID: 5, Group: "g", Quota: 5, Other: ratio},
		{ID: 4, CreatedAt: 10, Type: LogTypeConsume, ModelName: "alpha", TokenName: "earlier", TokenID: 6, Group: "g", Quota: 3, Other: ratio},
		{ID: 8, CreatedAt: 10, Type: LogTypeConsume, ModelName: "alpha", TokenName: "later", TokenID: 6, Group: "g", Quota: 4, Other: ratio},
		{ID: 9, CreatedAt: 10, Type: LogTypeConsume, ModelName: "alpha", TokenName: "kept", TokenID: 8, Group: "g", Quota: 1, Other: ratio},
		{ID: 10, CreatedAt: 20, Type: LogTypeConsume, ModelName: "alpha", TokenName: "", TokenID: 8, Group: "g", Quota: 1, Other: ratio},
		{ID: 11, CreatedAt: 40, Type: LogTypeConsume, ModelName: "alpha", TokenName: "plain", TokenID: 0, Group: "g", Quota: 1, Other: ratio},
		{ID: 12, CreatedAt: 50, Type: LogTypeConsume, ModelName: "alpha", TokenName: "other", TokenID: 0, Group: "g", Quota: 2, Other: ratio},
	}, nil, BillFilter{})

	type gotRow struct {
		model   string
		tokenID int
		name    string
		quota   int64
	}
	got := make([]gotRow, 0, len(bill.Rows))
	for _, row := range bill.Rows {
		got = append(got, gotRow{row.ModelName, row.TokenID, row.TokenName, row.ActualQuota})
	}
	assert.ElementsMatch(t, []gotRow{
		{"beta", 5, "new", 20},
		{"alpha", 5, "new", 15},
		{"alpha", 6, "later", 7},
		{"alpha", 8, "kept", 2},
		{"alpha", 0, "other", 2},
		{"alpha", 0, "plain", 1},
	}, got)
	assert.Equal(t, []string{"kept", "later", "new", "other", "plain"}, bill.Facets.Tokens)

	filtered := BuildUserBill([]BillSource{
		{ID: 1, CreatedAt: 10, Type: LogTypeConsume, ModelName: "alpha", TokenName: "old", TokenID: 5, Group: "g", Quota: 10, Other: ratio},
		{ID: 3, CreatedAt: 30, Type: LogTypeConsume, ModelName: "alpha", TokenName: "new", TokenID: 5, Group: "g", Quota: 5, Other: ratio},
	}, nil, BillFilter{TokenName: "old"})
	assert.Empty(t, filtered.Rows)
}

func TestQueryUserBillUsesCurrentTokenName(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	previousDB, previousLogDB := DB, LOG_DB
	DB, LOG_DB = db, db
	initCol()
	t.Cleanup(func() {
		DB, LOG_DB = previousDB, previousLogDB
		initCol()
	})
	require.NoError(t, db.AutoMigrate(&Log{}, &Model{}, &Vendor{}, &Token{}))
	require.NoError(t, db.Create(&Token{Id: 9, UserId: 4, Key: "live-key", Name: "current"}).Error)
	retired := &Token{Id: 11, UserId: 4, Key: "retired-key", Name: "retired"}
	require.NoError(t, db.Create(retired).Error)
	require.NoError(t, db.Delete(retired).Error)
	require.NoError(t, db.Create(&Token{Id: 13, UserId: 8, Key: "other-user", Name: "stolen"}).Error)

	ratio := `{"group_ratio":1}`
	logs := []Log{
		{UserId: 4, CreatedAt: 10, Type: LogTypeConsume, ModelName: "m", TokenName: "old", TokenId: 9, Group: "g", Quota: 10, Other: ratio},
		{UserId: 4, CreatedAt: 20, Type: LogTypeConsume, ModelName: "m", TokenName: "newer-log", TokenId: 9, Group: "h", Quota: 5, Other: ratio},
		{UserId: 4, CreatedAt: 10, Type: LogTypeConsume, ModelName: "m", TokenName: "historical", TokenId: 11, Group: "g", Quota: 7, Other: ratio},
		{UserId: 4, CreatedAt: 10, Type: LogTypeConsume, ModelName: "m", TokenName: "first", TokenId: 12, Group: "g", Quota: 1, Other: ratio},
		{UserId: 4, CreatedAt: 30, Type: LogTypeConsume, ModelName: "m", TokenName: "second", TokenId: 12, Group: "g", Quota: 2, Other: ratio},
		{UserId: 4, CreatedAt: 10, Type: LogTypeConsume, ModelName: "m", TokenName: "mine", TokenId: 13, Group: "g", Quota: 4, Other: ratio},
		{UserId: 4, CreatedAt: 20, Type: LogTypeConsume, ModelName: "m", TokenName: "mine-new", TokenId: 13, Group: "g", Quota: 6, Other: ratio},
	}
	for _, log := range logs {
		require.NoError(t, db.Create(&log).Error)
	}

	bill, err := QueryUserBill(context.Background(), 4, 1, 100, BillFilter{})
	require.NoError(t, err)

	type tokenModel struct {
		tokenID int
		model   string
		group   string
	}
	got := map[tokenModel]BillDetail{}
	for _, row := range bill.Rows {
		got[tokenModel{row.TokenID, row.ModelName, row.Group}] = row
	}
	assert.Equal(t, "current", got[tokenModel{9, "m", "g"}].TokenName)
	assert.Equal(t, int64(10), got[tokenModel{9, "m", "g"}].ActualQuota)
	assert.Equal(t, "current", got[tokenModel{9, "m", "h"}].TokenName)
	assert.Equal(t, "retired", got[tokenModel{11, "m", "g"}].TokenName)
	assert.Equal(t, "second", got[tokenModel{12, "m", "g"}].TokenName)
	assert.Equal(t, int64(3), got[tokenModel{12, "m", "g"}].ActualQuota)
	assert.Equal(t, "mine-new", got[tokenModel{13, "m", "g"}].TokenName)
	assert.Equal(t, int64(10), got[tokenModel{13, "m", "g"}].ActualQuota)
	assert.Equal(t, []string{"current", "mine-new", "retired", "second"}, bill.Facets.Tokens)
}
