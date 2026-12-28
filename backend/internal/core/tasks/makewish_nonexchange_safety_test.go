package tasks

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"caiyun/internal/core/api"
)

func TestMakeWishNewActionsAreAvailableForEveryAccountByDefault(t *testing.T) {
	for _, account := range []string{"fixture-owner", "fixture-neighbor"} {
		t.Run(account, func(t *testing.T) {
			task, _ := newMakewishNonexchangeFixture(t, []api.MakeWishTask{})
			task.SetAccountContext(account, "fixture-auth")
			for _, code := range []string{"PC_UPLOAD", "CREATE_NOTE", "BACKUP_FILE_V2", "AI_ERASE", "AI_AVATAR", "AI_SNAPSHOT"} {
				key, action := task.makewishAction(makewishNonexchangeRow(82000, code, true, false))
				if key == "" || action == nil {
					t.Fatalf("default action %s unavailable for %s", code, account)
				}
			}
		})
	}
}

func TestMakeWishUnknownAndManualUnfinishedRowsRemainPendingWithoutActions(t *testing.T) {
	for _, tc := range []struct {
		code    string
		pending bool
	}{
		{"UNRECOGNIZED_SERVER_TASK", true}, {"SHARE_ACTIVITY", true}, {"CLOUD_EXCHANGE", false},
	} {
		t.Run(tc.code, func(t *testing.T) {
			rows := []api.MakeWishTask{makewishNonexchangeRow(82001, tc.code, true, false)}
			task, f := newMakewishNonexchangeFixture(t, rows)
			f.handle = func(r *http.Request) (*http.Response, error) {
				t.Fatalf("unknown/manual task triggered %s", r.URL.Path)
				return nil, nil
			}
			if err := task.Run(); err != nil || task.Pending() != tc.pending {
				t.Fatalf("manual task state was lost: %v pending=%v", err, task.Pending())
			}
		})
	}
	task, _ := newMakewishNonexchangeFixture(t, []api.MakeWishTask{})
	if err := task.Run(); err != nil || !task.Pending() {
		t.Fatalf("an empty list incorrectly proved completion: %v", err)
	}
}

func TestMakeWishUncertainBasicCheckDoesNotLeadToASecondAdvanceOrRealAction(t *testing.T) {
	rows := []api.MakeWishTask{makewishNonexchangeRow(82002, "PC_UPLOAD", false, true)}
	task, f := newMakewishNonexchangeFixture(t, rows)
	f.needBootstrap = true
	f.handle = func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/ycloud/makewish/task/auto-advance" {
			t.Fatalf("uncertain basic check triggered %s", r.URL.Path)
		}
		return nil, errors.New("fixture-private-response connection loss")
	}
	if err := task.Run(); err == nil || !task.Pending() || strings.Contains(err.Error(), "fixture-private-response") || f.calls["POST /ycloud/makewish/task/auto-advance"] != 1 || f.listCalls != 1 {
		t.Fatalf("uncertain advance was replayed or lost: %v calls=%v", err, f.calls)
	}
}
