package runtime

import (
	"encoding/base64"
	"errors"
	"strings"
)

const (
	HistoryPageSize   = 6
	historyPagination = "cursor-v1"
)

var ErrInvalidHistoryCursor = errors.New("invalid history cursor")
var ErrHistoryIncomplete = errors.New("history incomplete")
var ErrHistorySnapshotChanged = errors.New("history snapshot changed")
var ErrHistoryRuntimeUpdateRequired = errors.New("history runtime update required")

func historyCursor(turnID string) string {
	return base64.RawURLEncoding.EncodeToString([]byte("v1:" + turnID))
}

func historyCursorTurnID(cursor string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	if len(cursor) > 512 {
		return "", ErrInvalidHistoryCursor
	}
	value, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || !strings.HasPrefix(string(value), "v1:") || len(value) <= 3 {
		return "", ErrInvalidHistoryCursor
	}
	return string(value[3:]), nil
}

func PaginateHistory(turns []HistoryTurn, before string) (HistoryPage, error) {
	end := len(turns)
	if before != "" {
		turnID, err := historyCursorTurnID(before)
		if err != nil {
			return HistoryPage{}, err
		}
		end = -1
		for index := range turns {
			if turns[index].ID == turnID {
				end = index
				break
			}
		}
		if end < 0 {
			return HistoryPage{}, ErrInvalidHistoryCursor
		}
	}
	start := end - HistoryPageSize
	if start < 0 {
		start = 0
	}
	pageTurns := append([]HistoryTurn(nil), turns[start:end]...)
	page := HistoryPage{Turns: pageTurns, HasMore: start > 0, Pagination: historyPagination}
	if page.HasMore && len(pageTurns) > 0 {
		page.NextCursor = historyCursor(pageTurns[0].ID)
	}
	return page, nil
}
