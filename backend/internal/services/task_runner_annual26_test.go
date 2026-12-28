package services

import (
	"io"
	"net/http"
	"strings"
	"testing"

	corehttp "caiyun/internal/core/http"
	"caiyun/internal/models"
)

type annual26RunnerTransport func(*http.Request) (*http.Response, error)

func (f annual26RunnerTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAnnual26CatalogDefaultsAndConfigSynchronization(t *testing.T) {
	catalog := NewTaskCatalog()
	def, ok := catalog.Get("annual26")
	if !ok || def.execute == nil || !def.DefaultEnabled || !def.RunInBatch {
		t.Fatal("annual26 was not registered for the safe default batch")
	}
	found := false
	for _, cfg := range catalog.ConfigModels() {
		if cfg.TaskType == "annual26" {
			found = true
			if !cfg.IsEnabled || !cfg.RunInBatch || cfg.TaskName != def.Name {
				t.Fatal("annual26 migration template does not match the catalog")
			}
		}
	}
	if !found {
		t.Fatal("annual26 is missing from task configuration synchronization")
	}
	if codes := catalog.ResolveBatchCodes([]*models.TaskConfig{{TaskType: "annual26", IsEnabled: false, RunInBatch: true}}); len(codes) != 0 {
		t.Fatal("administrator-disabled annual26 task reentered the batch")
	}
	for _, code := range catalog.DefaultBatchCodes() {
		if code == "makewish_exchange" || code == "poster_activity" {
			t.Fatal("non-exchange addition reenabled a manual exchange or expired poster task")
		}
	}
}

func TestAnnual26RunnerPreservesPendingAndDoesNotCountActivityPrizesAsCloud(t *testing.T) {
	for _, finished := range []bool{true, false} {
		t.Run(map[bool]string{true: "complete", false: "pending"}[finished], func(t *testing.T) {
			client := corehttp.NewClient(corehttp.WithTransport(annual26RunnerTransport(func(r *http.Request) (*http.Response, error) {
				body := `{"code":0,"data":0}`
				if fixture, ok := annual26MetadataFixture(r.URL.Path); ok {
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(fixture)), Request: r}, nil
				}
				if r.Method != "GET" {
					t.Fatal("runner tried to fabricate an unfinished event")
				}
				if strings.HasSuffix(r.URL.Path, "/task/list") {
					body = `{"code":0,"data":[{"taskId":811,"taskName":"真实事件任务","manualComplete":false,"finish":false}]}`
					if finished {
						body = strings.Replace(body, `"finish":false`, `"finish":true`, 1)
					}
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})))
			client.SetJWTToken("fixture-runner-jwt")
			client.SetAuth("fixture-runner-basic")
			runner := &TaskRunner{httpClient: client, account: &models.Account{Phone: "annual-fixture-runner"}}
			result, err := NewTaskCatalog().Execute(runner, "annual26")
			want := "pending"
			if finished {
				want = "success"
			}
			if err != nil || result.TaskType != "annual26" || result.Status != want || result.CloudGained != 0 || result.Message == "" {
				t.Fatalf("runner lost completion/reward semantics: err=%v result=%+v", err, result)
			}
		})
	}
	if result := (&TaskRunner{}).runAnnual26Task(); result.Status != "failed" {
		t.Fatal("runner accepted an absent account context")
	}
}
