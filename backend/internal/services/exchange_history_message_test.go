package services

import (
	"math/rand"
	"strings"
	"testing"

	"caiyun/internal/models"
)

var legacyHistoryMessageReplacer = strings.NewReplacer(" ", "", "\t", "", "\r", "", "\n", "", "　", "", "-", "", "_", "")

// Snapshot of the classifier before the fast path. Keep this independent from
// production normalization and marker definitions for differential checks.
func legacyExchangeMonthlyLockMessage(message string) bool {
	msg := legacyHistoryMessageReplacer.Replace(strings.TrimSpace(strings.ToLower(message)))
	if msg == "" {
		return false
	}
	for _, marker := range []string{"已安排任务", "正在抢兑", "避免同月重复兑换", "获取本月同系列抢兑锁失败", "跳过本次执行"} {
		if strings.Contains(msg, marker) {
			return false
		}
	}
	for _, marker := range []string{"本月已兑换", "本月已兑", "本月限兑", "本月限购", "每月限兑", "每月限购", "每月只能", "该类商品本月", "该类型商品本月", "重复兑换", "重复兑奖"} {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func TestExchangeHistoryMessagePreservesLegacyClassification(t *testing.T) {
	locks := []string{"本月已兑换", "本月已兑", "本月限兑", "本月限购", "每月限兑", "每月限购", "每月只能", "该类商品本月", "该类型商品本月", "重复兑换", "重复兑奖"}
	coordination := []string{"已安排任务", "正在抢兑", "避免同月重复兑换", "获取本月同系列抢兑锁失败", "跳过本次执行"}
	check := func(message string, want bool) {
		t.Helper()
		if old := legacyExchangeMonthlyLockMessage(message); old != want {
			t.Fatalf("invalid legacy fixture %q: got %v, want %v", message, old, want)
		}
		if got := isExchangeMonthlySeriesLockMessage(message); got != want {
			t.Fatalf("classification changed for %q: got %v, want %v", message, got, want)
		}
	}
	for _, lock := range locks {
		check(lock, true)
		for _, separator := range []string{" ", "\t", "\r", "\n", "　", "-", "_", " \t　-_\r\n"} {
			joined := strings.Join(strings.Split(lock, ""), separator)
			check("\u00a0UPPER-IİΣ\u2003"+joined+"\u0085", true)
		}
		for _, excluded := range coordination {
			check(lock+"；"+excluded, false)
			check(excluded+"；"+lock, false)
			check(strings.Join(strings.Split(lock+excluded, ""), "_"), false)
		}
	}
	for _, message := range []string{"", "奖品单日已耗尽", "云朵不足", "滑块验证参数不能为空", "每\u00a0月只能", "重\u2003复兑换", "_ -　\n", "MONTHLY LIMIT", "\xff\xfe"} {
		check(message, false)
	}
	// Normalization lowercases/decodes before removing separators. Removing
	// separators between invalid UTF-8 bytes first could synthesize a receipt.
	for _, message := range []string{"\xe6_\x9c_\xac月已兑换", "\xff本月已兑", "重\xe5_\xa4_\x8d兑换", "本月已兑\xff；正在抢兑", "\xe6\x9c_\xac月已兑换"} {
		if got, want := isExchangeMonthlySeriesLockMessage(message), legacyExchangeMonthlyLockMessage(message); got != want {
			t.Fatalf("malformed UTF-8 changed classification for %q: got %v, want %v", message, got, want)
		}
	}
}

func TestExchangeHistoryMessageDifferentialCorpus(t *testing.T) {
	rng := rand.New(rand.NewSource(20261227))
	fragments := []string{"本月已兑", "重复兑奖", "每月只能", "奖品单日已耗尽", "已安排任务", "正在抢兑", "跳过本次执行", "_", "　", "\u2003", "\xff", "IİΣ", " \t\n-", ""}
	for range 10000 {
		var text strings.Builder
		for range rng.Intn(12) {
			if rng.Intn(4) == 0 {
				text.WriteByte(byte(rng.Intn(256)))
			} else {
				text.WriteString(fragments[rng.Intn(len(fragments))])
			}
		}
		message := text.String()
		if got, want := isExchangeMonthlySeriesLockMessage(message), legacyExchangeMonthlyLockMessage(message); got != want {
			t.Fatalf("classifier differs from legacy for %q: got %v, want %v", message, got, want)
		}
	}
}

func TestExchangeHistoryCanonicalMessagesDoNotAllocate(t *testing.T) {
	for _, message := range []string{"奖品单日已耗尽", "云朵不足", "每月只能兑换一次", "本月已兑；跳过本次执行"} {
		if got := testing.AllocsPerRun(1000, func() { isExchangeMonthlySeriesLockMessage(message) }); got != 0 {
			t.Fatalf("canonical message %q allocated %.1f times, want zero", message, got)
		}
	}
}

func TestExchangeHistoryMessageKeepsOutcomeProtection(t *testing.T) {
	for _, record := range []*models.ExchangeRecord{
		{Status: "failed", Outcome: "unknown", Message: "奖品单日已耗尽"},
		{Status: "failed", Outcome: "unknown", Message: "跳过本次执行"},
		{Status: "success", Outcome: "accepted", Message: "跳过本次执行"},
	} {
		if !exchangeRecordLocksMonthlySeries(record) {
			t.Fatalf("message fast path overrode a protected outcome: %+v", record)
		}
	}
}

func FuzzExchangeHistoryMessageMatchesLegacy(f *testing.F) {
	for _, message := range []string{
		"", "奖品单日已耗尽", "本月已兑换同类商品", "每 月 只 能兑换一次", "重复兑奖", "本月已兑；跳过本次执行",
		"\u00a0本月已兑\u2003", "本月已兑\xff", "\xe6_\x9c_\xac月已兑换", "重\xe5_\xa4_\x8d兑奖", "已安排任务；重复兑换",
	} {
		f.Add(message)
	}
	f.Fuzz(func(t *testing.T, message string) {
		if got, want := isExchangeMonthlySeriesLockMessage(message), legacyExchangeMonthlyLockMessage(message); got != want {
			t.Fatalf("classifier differs from legacy for %q: got %v, want %v", message, got, want)
		}
	})
}

func BenchmarkExchangeHistoryMessageVariants(b *testing.B) {
	for _, tc := range []struct {
		name, message string
		want          bool
	}{
		{"sold_out", "奖品单日已耗尽", false},
		{"balance", "云朵不足", false},
		{"monthly", "每月只能兑换一次", true},
		{"coordination", "本月音乐类会员已有任务正在抢兑或已锁定，跳过本次执行", false},
		{"separators", "每 月　只_能-兑\t换\n一次", true},
		{"spaced_failure", "  奖品单日已耗尽 \t", false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			for _, implementation := range []struct {
				name string
				fn   func(string) bool
			}{{"legacy", legacyExchangeMonthlyLockMessage}, {"current", isExchangeMonthlySeriesLockMessage}} {
				b.Run(implementation.name, func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						if got := implementation.fn(tc.message); got != tc.want {
							b.Fatal("unexpected message classification")
						}
					}
				})
			}
		})
	}
}
