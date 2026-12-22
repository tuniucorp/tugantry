package runtime

import (
	"errors"
	"fmt"
	"testing"
)

func TestPaginateHistoryUsesFixedSixTurnCursorPages(t *testing.T) {
	turns := make([]HistoryTurn, 14)
	for index := range turns {
		turns[index].ID = fmt.Sprintf("turn-%02d", index+1)
	}
	latest, err := PaginateHistory(turns, "")
	if err != nil || len(latest.Turns) != HistoryPageSize || latest.Turns[0].ID != "turn-09" || !latest.HasMore || latest.NextCursor == "" {
		t.Fatalf("latest=%+v err=%v", latest, err)
	}
	previous, err := PaginateHistory(turns, latest.NextCursor)
	if err != nil || len(previous.Turns) != HistoryPageSize || previous.Turns[0].ID != "turn-03" || !previous.HasMore {
		t.Fatalf("previous=%+v err=%v", previous, err)
	}
	oldest, err := PaginateHistory(turns, previous.NextCursor)
	if err != nil || len(oldest.Turns) != 2 || oldest.Turns[0].ID != "turn-01" || oldest.HasMore || oldest.NextCursor != "" {
		t.Fatalf("oldest=%+v err=%v", oldest, err)
	}
}

func TestPaginateHistoryRejectsInvalidCursor(t *testing.T) {
	if _, err := PaginateHistory([]HistoryTurn{{ID: "turn-01"}}, "invalid"); !errors.Is(err, ErrInvalidHistoryCursor) {
		t.Fatalf("err=%v", err)
	}
}
