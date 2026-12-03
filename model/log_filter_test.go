package model

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestGetUserLogsFiltersRenamedTokenByID(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	previousLogDB := LOG_DB
	LOG_DB = db
	initCol()
	t.Cleanup(func() {
		LOG_DB = previousLogDB
		initCol()
	})
	require.NoError(t, db.AutoMigrate(&Log{}))

	logs := []Log{
		{UserId: 4, CreatedAt: 10, Type: LogTypeConsume, TokenName: "old", TokenId: 5, ModelName: "m"},
		{UserId: 4, CreatedAt: 20, Type: LogTypeConsume, TokenName: "new", TokenId: 5, ModelName: "m"},
		{UserId: 4, CreatedAt: 30, Type: LogTypeConsume, TokenName: "new", TokenId: 8, ModelName: "m"},
		{UserId: 4, CreatedAt: 40, Type: LogTypeConsume, TokenName: "old", TokenId: 0, ModelName: "m"},
	}
	for _, log := range logs {
		require.NoError(t, db.Create(&log).Error)
	}

	byID, total, err := GetUserLogs(4, LogFilter{TokenID: 5, TokenName: "new"}, 0, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)
	names := make([]string, 0, len(byID))
	for _, log := range byID {
		assert.Equal(t, 5, log.TokenId)
		names = append(names, log.TokenName)
	}
	assert.ElementsMatch(t, []string{"old", "new"}, names)

	byName, nameTotal, err := GetUserLogs(4, LogFilter{TokenName: "old"}, 0, 20)
	require.NoError(t, err)
	assert.Equal(t, int64(2), nameTotal)
	ids := make([]int, 0, len(byName))
	for _, log := range byName {
		ids = append(ids, log.TokenId)
	}
	assert.ElementsMatch(t, []int{5, 0}, ids)
}
