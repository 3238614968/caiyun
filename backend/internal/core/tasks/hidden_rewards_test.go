package tasks

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	coreapi "caiyun/internal/core/api"
	corehttp "caiyun/internal/core/http"
)

type hiddenRewardRoundTrip func(*http.Request) (*http.Response, error)

func (f hiddenRewardRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func hiddenRewardReply(req *http.Request, body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: req}
}

func TestHiddenRewardsClaimsOnlyEligibleRewards(t *testing.T) {
	var registered, accepted, activated int
	client := corehttp.NewClient(corehttp.WithTransport(hiddenRewardRoundTrip(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/market/signin/page/signTask":
			return hiddenRewardReply(req, `{"code":0,"result":[{"id":105},{"id":120},{"id":434},{"id":548},{"id":549},{"id":550},{"id":551}]}`), nil
		case "/ycloud/openemailsms-service/openEmailsms/getTaskInfo":
			return hiddenRewardReply(req, `{"code":0,"result":{}}`), nil
		case "/ycloud/openemailsms-service/openEmailsms/reward":
			return hiddenRewardReply(req, `{"code":411}`), nil
		case "/ycloud/simple/springgift/home":
			return hiddenRewardReply(req, springGiftHomeFixture(registered > 0, false, false, 0)), nil
		case "/ycloud/simple/springgift/task/register":
			body, _ := io.ReadAll(req.Body)
			if string(body) != "{}" || !strings.HasPrefix(req.Header.Get("Content-Type"), "application/json") {
				t.Fatalf("springgift registration body=%s contentType=%s", body, req.Header.Get("Content-Type"))
			}
			registered++
			return hiddenRewardReply(req, `{"code":0}`), nil
		case "/ycloud/simple/springgift/prize/list", "/ycloud/simple/springgift/lottery/records":
			return hiddenRewardReply(req, `{"code":0,"result":[]}`), nil
		case "/ycloud/signin/page/infoV3":
			return hiddenRewardReply(req, `{"code":0,"result":{"toReceive":30,"receiveList":[{"cloudType":0,"cloudNum":20},{"cloudType":1,"cloudNum":10}]}}`), nil
		case "/ycloud/fivenewcomer/upgradeGifts/getPrizeRecord":
			return hiddenRewardReply(req, `{"code":0,"result":[]}`), nil
		case "/ycloud/fivenewcomer/upgradeGifts/getPrize":
			activated++
			t.Fatal("upgrade gift activated without record")
		case "/ycloud/api/prize/query":
			if req.URL.Query().Get("marketName") == "National_NewLoginGif" {
				return hiddenRewardReply(req, `{"code":0}`), nil
			}
			return hiddenRewardReply(req, `{"code":410}`), nil
		case "/ycloud/api/prize/accept":
			body, _ := io.ReadAll(req.Body)
			if !strings.Contains(string(body), "National_NewLoginGif") {
				t.Fatalf("wrong prize acceptance: %s", body)
			}
			accepted++
			return hiddenRewardReply(req, `{"code":0}`), nil
		default:
			t.Fatalf("unexpected hidden rewards endpoint: %s", req.URL)
		}
		return nil, nil
	})))
	task := NewHiddenRewardsTask(client, nil)
	if err := task.Run(); err != nil {
		t.Fatal(err)
	}
	if registered != 1 || accepted != 1 || activated != 0 {
		t.Fatalf("registered=%d accepted=%d activated=%d", registered, accepted, activated)
	}
	if !task.Pending() || !strings.Contains(task.Message(), "待领云朵30") || !strings.Contains(task.Message(), "隐藏548=true") {
		t.Fatalf("hidden rewards pending=%v message=%s", task.Pending(), task.Message())
	}
}

func springGiftHomeFixture(registered, completed, taskComplete bool, remaining int) string {
	return fmt.Sprintf(`{"code":0,"result":{"checkin":{"todayRegistered":%t,"todayCompleted":%t,"completedDays":0,"totalDays":31},"task":{"id":"asset_check","name":"fixture photo task","complete":%t},"lottery":{"remainCount":%d},"bag":{"used":false,"prizeName":"","prizeStatus":null}}}`, registered, completed, taskComplete, remaining)
}

func springGiftFixtureTask(t *testing.T, reply hiddenRewardRoundTrip) *HiddenRewardsTask {
	t.Helper()
	client := corehttp.NewClient(corehttp.WithTransport(reply))
	client.SetJWTToken("fixture-springgift-jwt")
	return NewHiddenRewardsTask(client, nil)
}

func TestSpringGiftAPIUsesCurrentJSONRoutesAndAccountScopedJWT(t *testing.T) {
	for _, fixture := range []struct {
		path, method, body string
		call               func(*coreapi.CaiyunAPI) (*coreapi.CaiyunResponse, error)
	}{
		{"home", "GET", "", (*coreapi.CaiyunAPI).SpringGiftHome},
		{"task/register", "POST", "{}", (*coreapi.CaiyunAPI).RegisterSpringGiftTask},
		{"lottery/draw", "POST", `{"isClient":true}`, (*coreapi.CaiyunAPI).DrawSpringGift},
		{"bag/open", "POST", `{"isClient":true}`, (*coreapi.CaiyunAPI).OpenSpringGiftBag},
		{"prize/list", "GET", "", (*coreapi.CaiyunAPI).SpringGiftPrizeList},
		{"lottery/records?pageNo=2&pageSize=7", "GET", "", func(api *coreapi.CaiyunAPI) (*coreapi.CaiyunResponse, error) {
			return api.SpringGiftLotteryRecords(2, 7)
		}},
	} {
		t.Run(fixture.path, func(t *testing.T) {
			for _, token := range []string{"fixture-account-one", "fixture-account-two"} {
				calls := 0
				client := corehttp.NewClient(corehttp.WithTransport(hiddenRewardRoundTrip(func(req *http.Request) (*http.Response, error) {
					calls++
					var body []byte
					if req.Body != nil {
						body, _ = io.ReadAll(req.Body)
					}
					if req.URL.Scheme != "https" || req.URL.Host != "m.mcloud.139.com" || req.URL.RequestURI() != "/ycloud/simple/springgift/"+fixture.path || req.Method != fixture.method || string(body) != fixture.body {
						t.Fatalf("unexpected request: %s %s body=%s", req.Method, req.URL, body)
					}
					if req.Header.Get("jwtToken") != token || len(req.Header.Values("jwtToken")) != 1 || req.Header.Get("Authorization") != "Basic fixture-basic" {
						t.Fatalf("request did not preserve the current account's market credentials")
					}
					if req.Header.Get("Idempotency-Key") != "" || (fixture.method == "POST" && !strings.HasPrefix(req.Header.Get("Content-Type"), "application/json")) {
						t.Fatal("mutation must use JSON without opting into replay")
					}
					return hiddenRewardReply(req, `{"code":0,"result":[]}`), nil
				})))
				client.SetAuth("fixture-basic")
				client.SetJWTToken(token)
				client.SetJWTTokenGP("fixture-other-gateway")
				if _, err := fixture.call(coreapi.NewCaiyunAPI(client)); err != nil || calls != 1 {
					t.Fatalf("calls=%d err=%v", calls, err)
				}
			}
		})
	}
}

func TestSpringGiftRecordsRejectInvalidPaginationWithoutRequests(t *testing.T) {
	task := springGiftFixtureTask(t, func(req *http.Request) (*http.Response, error) {
		t.Fatalf("invalid pagination issued %s", req.URL)
		return nil, nil
	})
	for _, page := range [][2]int{{0, 20}, {-1, 20}, {1, 0}, {1, -1}} {
		if _, err := task.api.SpringGiftLotteryRecords(page[0], page[1]); err == nil {
			t.Fatalf("accepted invalid page %v", page)
		}
	}
}

func TestSpringGiftRegistrationNeedsHomeConfirmedCompletion(t *testing.T) {
	for _, fixture := range []struct {
		name                                   string
		initialRegistered, completed, taskDone bool
		pending                                bool
	}{
		{"registration alone", false, false, false, true},
		{"photo completion confirmed by home", false, true, true, false},
		{"checkin alone", false, true, false, true},
		{"task alone", false, false, true, true},
		{"already registered but not completed", true, false, false, true},
		{"already completed", true, true, true, false},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			homes, registrations, inventories := 0, 0, 0
			task := springGiftFixtureTask(t, func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/ycloud/simple/springgift/home":
					homes++
					if !fixture.initialRegistered && homes == 1 {
						return hiddenRewardReply(req, springGiftHomeFixture(false, false, false, 0)), nil
					}
					return hiddenRewardReply(req, springGiftHomeFixture(true, fixture.completed, fixture.taskDone, 0)), nil
				case "/ycloud/simple/springgift/task/register":
					registrations++
					return hiddenRewardReply(req, `{"code":0}`), nil
				case "/ycloud/simple/springgift/prize/list":
					inventories++
					return hiddenRewardReply(req, `{"code":0,"result":[]}`), nil
				case "/ycloud/simple/springgift/lottery/records":
					inventories++
					if req.URL.RawQuery != "pageNo=1&pageSize=20" {
						t.Fatalf("unbounded records query: %s", req.URL)
					}
					return hiddenRewardReply(req, `{"code":0,"result":{}}`), nil
				default:
					t.Fatalf("no automatic photo upload, bag opening or extra drawing is allowed: %s", req.URL)
					return nil, nil
				}
			})
			message, err := task.runSpringGift()
			wantRegisters := 1
			if fixture.initialRegistered {
				wantRegisters = 0
			}
			if err != nil || task.Pending() != fixture.pending || registrations != wantRegisters || homes != 1+wantRegisters || inventories != 2 {
				t.Fatalf("homes=%d registrations=%d inventories=%d pending=%v message=%s err=%v", homes, registrations, inventories, task.Pending(), message, err)
			}
			if strings.Contains(message, "今日任务已完成") == fixture.pending || !strings.Contains(message, "不自动开袋") {
				t.Fatal(message)
			}
		})
	}
}

func TestSpringGiftRegistrationAcknowledgementCannotReplaceHomeConfirmation(t *testing.T) {
	for _, reply := range []string{`{"code":0}`, `{"code":5006,"msg":"已存在该任务记录"}`} {
		t.Run(reply, func(t *testing.T) {
			homes, registrations := 0, 0
			task := springGiftFixtureTask(t, func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/ycloud/simple/springgift/home":
					homes++
					return hiddenRewardReply(req, springGiftHomeFixture(false, false, false, 3)), nil
				case "/ycloud/simple/springgift/task/register":
					registrations++
					return hiddenRewardReply(req, reply), nil
				default:
					t.Fatalf("unconfirmed registration progressed to %s", req.URL)
					return nil, nil
				}
			})
			message, err := task.runSpringGift()
			if err != nil || !task.Pending() || homes != 2 || registrations != 1 || !strings.Contains(message, "新登记0项、此前已登记0项") || !strings.Contains(message, "登记结果未确认") {
				t.Fatalf("homes=%d registrations=%d pending=%v message=%s err=%v", homes, registrations, task.Pending(), message, err)
			}
		})
	}
}

func TestSpringGiftRejectsIncompleteHomeWithoutWrites(t *testing.T) {
	valid := springGiftHomeFixture(false, false, false, 1)
	for _, body := range []string{
		`{"code":0}`, `{"code":0,"result":{}}`, `{"code":0,"result":[]}`,
		strings.Replace(valid, `"todayRegistered":false`, `"todayRegistered":null`, 1),
		strings.Replace(valid, `"todayCompleted":false`, `"todayCompleted":null`, 1),
		strings.Replace(valid, `"complete":false`, `"complete":null`, 1),
		strings.Replace(valid, `"id":"asset_check"`, `"id":""`, 1),
		strings.Replace(valid, `"used":false`, `"used":null`, 1),
		strings.Replace(valid, `"remainCount":1`, `"remainCount":null`, 1),
		strings.Replace(valid, `"remainCount":1`, `"remainCount":-1`, 1),
		strings.Replace(valid, `"remainCount":1`, `"remainCount":1.5`, 1),
	} {
		t.Run(body, func(t *testing.T) {
			calls := 0
			task := springGiftFixtureTask(t, func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != "GET" || req.URL.Path != "/ycloud/simple/springgift/home" {
					t.Fatalf("incomplete home caused %s %s", req.Method, req.URL)
				}
				return hiddenRewardReply(req, body), nil
			})
			message, err := task.runSpringGift()
			if err == nil || !task.Pending() || calls != 1 || strings.Contains(message, "今日任务已完成") {
				t.Fatalf("calls=%d pending=%v message=%s err=%v", calls, task.Pending(), message, err)
			}
		})
	}
}

func TestSpringGiftUnknownTaskDoesNotInventAnAction(t *testing.T) {
	task := springGiftFixtureTask(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/ycloud/simple/springgift/home":
			return hiddenRewardReply(req, strings.Replace(springGiftHomeFixture(false, false, false, 0), "asset_check", "unknown_fixture_task", 1)), nil
		case "/ycloud/simple/springgift/prize/list", "/ycloud/simple/springgift/lottery/records":
			return hiddenRewardReply(req, `{"code":0,"result":[]}`), nil
		default:
			t.Fatalf("unknown task triggered %s", req.URL)
			return nil, nil
		}
	})
	message, err := task.runSpringGift()
	if err != nil || !task.Pending() || !strings.Contains(message, "未执行未知任务协议") {
		t.Fatalf("pending=%v message=%s err=%v", task.Pending(), message, err)
	}
}

func TestSpringGiftConfirmedDrawsRetainEarnedChanceBound(t *testing.T) {
	for _, initial := range []int{2, 23} {
		t.Run(fmt.Sprint(initial), func(t *testing.T) {
			remaining, homes, draws, inventories := initial, 0, 0, 0
			task := springGiftFixtureTask(t, func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/ycloud/simple/springgift/home":
					homes++
					return hiddenRewardReply(req, springGiftHomeFixture(true, true, true, remaining)), nil
				case "/ycloud/simple/springgift/lottery/draw":
					if homes != draws+1 {
						t.Fatal("draw was not preceded by a fresh home confirmation")
					}
					draws++
					remaining--
					return hiddenRewardReply(req, `{"code":0}`), nil
				case "/ycloud/simple/springgift/prize/list", "/ycloud/simple/springgift/lottery/records":
					inventories++
					return hiddenRewardReply(req, `{"code":0,"result":[]}`), nil
				default:
					t.Fatalf("unexpected mutation: %s", req.URL)
					return nil, nil
				}
			})
			message, err := task.runSpringGift()
			want := min(initial, 20)
			if err != nil || draws != want || homes != want+1 || inventories != 2 || task.Pending() != (initial > 20) || !strings.Contains(message, fmt.Sprintf("抽奖%d次", want)) {
				t.Fatalf("homes=%d draws=%d inventories=%d pending=%v message=%s err=%v", homes, draws, inventories, task.Pending(), message, err)
			}
		})
	}
}

func TestSpringGiftDrawAcknowledgementNeedsChanceConsumption(t *testing.T) {
	for _, remaining := range []int{0, 2, 3} {
		t.Run(fmt.Sprint(remaining), func(t *testing.T) {
			homes, draws := 0, 0
			task := springGiftFixtureTask(t, func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/ycloud/simple/springgift/home":
					homes++
					count := 2
					if homes > 1 {
						count = remaining
					}
					return hiddenRewardReply(req, springGiftHomeFixture(true, true, true, count)), nil
				case "/ycloud/simple/springgift/lottery/draw":
					draws++
					return hiddenRewardReply(req, `{"code":0}`), nil
				default:
					t.Fatalf("unconfirmed draw progressed to %s", req.URL)
					return nil, nil
				}
			})
			message, err := task.runSpringGift()
			if err != nil || !task.Pending() || homes != 2 || draws != 1 || !strings.Contains(message, "抽奖0次") || !strings.Contains(message, "抽奖次数变化未确认") {
				t.Fatalf("homes=%d draws=%d pending=%v message=%s err=%v", homes, draws, task.Pending(), message, err)
			}
		})
	}
}

func TestSpringGiftUncertainMutationsAreRefetchedButNeverReplayed(t *testing.T) {
	for _, path := range []string{"task/register", "lottery/draw"} {
		for _, outcome := range []string{"lost response", "HTTP 500", "HTTP 307", "HTTP 308", "malformed response"} {
			t.Run(path+"/"+outcome, func(t *testing.T) {
				homes, writes := 0, 0
				task := springGiftFixtureTask(t, func(req *http.Request) (*http.Response, error) {
					if req.URL.Path == "/ycloud/simple/springgift/home" {
						homes++
						remaining := 2
						if path == "lottery/draw" {
							remaining -= writes
						}
						return hiddenRewardReply(req, springGiftHomeFixture(path != "task/register" || writes > 0, false, false, remaining)), nil
					}
					if req.URL.Path != "/ycloud/simple/springgift/"+path || req.Method != "POST" {
						t.Fatalf("uncertain write progressed to %s %s", req.Method, req.URL)
					}
					writes++
					switch outcome {
					case "lost response":
						return nil, errors.New("fixture response lost")
					case "HTTP 500":
						resp := hiddenRewardReply(req, `{"code":500}`)
						resp.StatusCode = 500
						return resp, nil
					case "HTTP 307", "HTTP 308":
						resp := hiddenRewardReply(req, "")
						resp.StatusCode = 307
						if outcome == "HTTP 308" {
							resp.StatusCode = 308
						}
						resp.Header.Set("Location", req.URL.String()+"?fixture-replay=1")
						return resp, nil
					default:
						return hiddenRewardReply(req, `not-json`), nil
					}
				})
				message, err := task.runSpringGift()
				if err == nil || !task.Pending() || homes != 2 || writes != 1 || !strings.Contains(message, "新登记0项") || !strings.Contains(message, "抽奖0次") || !strings.Contains(message, "已停止且不重试") {
					t.Fatalf("homes=%d writes=%d pending=%v message=%s err=%v", homes, writes, task.Pending(), message, err)
				}
			})
		}
	}
}

func TestSpringGiftActivityRestrictionStopsOnlyMonthlyChannel(t *testing.T) {
	for _, path := range []string{"home", "task/register", "lottery/draw", "prize/list", "lottery/records"} {
		for _, code := range []string{"10010020", `"10010020"`} {
			t.Run(path+"/"+code, func(t *testing.T) {
				stopped, restrictedCalls, otherMarkets := false, 0, 0
				job := taskStepTestJob(t, func(req *http.Request) string {
					if strings.HasPrefix(req.URL.Path, "/ycloud/simple/springgift/") {
						if stopped {
							t.Fatalf("restricted activity continued to %s", req.URL)
						}
						if req.URL.Path == "/ycloud/simple/springgift/"+path {
							stopped = true
							restrictedCalls++
							return fmt.Sprintf(`{"code":%s,"msg":"fixture activity qualification"}`, code)
						}
						switch req.URL.Path {
						case "/ycloud/simple/springgift/home":
							remaining := 0
							if path == "lottery/draw" {
								remaining = 3
							}
							return springGiftHomeFixture(path != "task/register", path != "task/register", path != "task/register", remaining)
						case "/ycloud/simple/springgift/prize/list":
							return `{"code":0,"result":[]}`
						default:
							t.Fatalf("unexpected monthly route: %s", req.URL)
						}
					}
					switch req.URL.Path {
					case "/market/signin/page/signTask":
						return `{"code":0,"result":[{"id":1},{"id":2},{"id":3},{"id":4},{"id":5},{"id":6},{"id":7}]}`
					case "/ycloud/openemailsms-service/openEmailsms/getTaskInfo", "/ycloud/fivenewcomer/upgradeGifts/getPrizeRecord":
						return `{"code":602}`
					case "/ycloud/signin/page/infoV3":
						return `{"code":0,"result":{"toReceive":0,"receiveList":[]}}`
					case "/ycloud/api/prize/query":
						otherMarkets++
						return `{"code":410}`
					default:
						t.Fatalf("unexpected hidden-rewards route: %s", req.URL)
						return ""
					}
				})
				task := NewHiddenRewardsTask(job.client, nil)
				err := task.Run()
				if err != nil || !task.Pending() || restrictedCalls != 1 || otherMarkets != len(hiddenPrizeMarkets) || !strings.Contains(task.Message(), "code=10010020") || !strings.Contains(task.Message(), "抽奖0次") {
					t.Fatalf("restrictions=%d otherMarkets=%d pending=%v message=%s err=%v", restrictedCalls, otherMarkets, task.Pending(), task.Message(), err)
				}
			})
		}
	}
}

func TestSpringGiftFailedMutationConfirmationStaysPending(t *testing.T) {
	for _, path := range []string{"task/register", "lottery/draw"} {
		for _, fixture := range []struct {
			body   string
			failed bool
		}{
			{`{"code":602}`, false},
			{`{"code":10010020}`, false},
			{`{"code":90001,"msg":"fixture expired"}`, true},
			{`{"code":0,"result":null}`, true},
		} {
			t.Run(path+"/"+fixture.body, func(t *testing.T) {
				homes, writes := 0, 0
				task := springGiftFixtureTask(t, func(req *http.Request) (*http.Response, error) {
					if req.URL.Path == "/ycloud/simple/springgift/home" {
						homes++
						if homes > 1 {
							return hiddenRewardReply(req, fixture.body), nil
						}
						complete := path == "lottery/draw"
						return hiddenRewardReply(req, springGiftHomeFixture(complete, complete, complete, 2)), nil
					}
					if req.URL.Path != "/ycloud/simple/springgift/"+path {
						t.Fatalf("failed confirmation progressed to %s", req.URL)
					}
					writes++
					return hiddenRewardReply(req, `{"code":0}`), nil
				})
				message, err := task.runSpringGift()
				if (err != nil) != fixture.failed || !task.Pending() || homes != 2 || writes != 1 || strings.Contains(message, "今日任务已完成") || !strings.Contains(message, "新登记0项") || !strings.Contains(message, "抽奖0次") {
					t.Fatalf("homes=%d writes=%d pending=%v message=%s err=%v", homes, writes, task.Pending(), message, err)
				}
			})
		}
	}
}

func TestSpringGiftOtherMutationErrorsRemainFailures(t *testing.T) {
	for _, path := range []string{"task/register", "lottery/draw"} {
		for _, code := range []int{500, 602, 5006, 90001} {
			t.Run(fmt.Sprintf("%s/%d", path, code), func(t *testing.T) {
				homes, writes := 0, 0
				task := springGiftFixtureTask(t, func(req *http.Request) (*http.Response, error) {
					if req.URL.Path == "/ycloud/simple/springgift/home" {
						homes++
						complete := path == "lottery/draw"
						return hiddenRewardReply(req, springGiftHomeFixture(complete, complete, complete, 2)), nil
					}
					if req.URL.Path != "/ycloud/simple/springgift/"+path {
						t.Fatalf("failed mutation progressed to %s", req.URL)
					}
					writes++
					return hiddenRewardReply(req, fmt.Sprintf(`{"code":%d,"msg":"fixture failure"}`, code)), nil
				})
				message, err := task.runSpringGift()
				if err == nil || !task.Pending() || homes != 2 || writes != 1 || !strings.Contains(message, "新登记0项") || !strings.Contains(message, "抽奖0次") {
					t.Fatalf("homes=%d writes=%d pending=%v message=%s err=%v", homes, writes, task.Pending(), message, err)
				}
			})
		}
	}
}

func TestSpringGiftBagHelperPreservesRestrictionAndDoesNotRetry(t *testing.T) {
	for _, outcome := range []string{"restricted", "lost response", "HTTP 500", "HTTP 307", "HTTP 308"} {
		t.Run(outcome, func(t *testing.T) {
			calls := 0
			task := springGiftFixtureTask(t, func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Path != "/ycloud/simple/springgift/bag/open" || req.Method != "POST" {
					t.Fatalf("unexpected bag helper request: %s %s", req.Method, req.URL)
				}
				if outcome == "lost response" {
					return nil, errors.New("fixture response lost")
				}
				resp := hiddenRewardReply(req, `{"code":10010020,"msg":"fixture activity qualification"}`)
				switch outcome {
				case "HTTP 500":
					resp.StatusCode = 500
				case "HTTP 307", "HTTP 308":
					resp.StatusCode = 307
					if outcome == "HTTP 308" {
						resp.StatusCode = 308
					}
					resp.Header.Set("Location", req.URL.String()+"?fixture-replay=1")
				}
				return resp, nil
			})
			resp, err := task.api.OpenSpringGiftBag()
			if calls != 1 || (err == nil) != (outcome == "restricted") || (outcome == "restricted" && !responseCodeIs(resp, 10010020)) {
				t.Fatalf("calls=%d response=%+v err=%v", calls, resp, err)
			}
		})
	}
}
