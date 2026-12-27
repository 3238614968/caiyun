package services

import (
	"math/rand"
	"strings"
	"testing"
)

var legacySeriesTextReplacer = strings.NewReplacer(" ", "", "\t", "", "\r", "", "\n", "", "　", "", "-", "", "_", "")

func legacyNormalizeExchangeSeriesText(text string) string {
	return legacySeriesTextReplacer.Replace(strings.TrimSpace(strings.ToLower(text)))
}

func TestExchangeSeriesNormalizationMatchesLegacy(t *testing.T) {
	values := []string{
		"", "音乐类会员", "视频类会员", "qq音乐月卡", "QQ音乐月卡", "自定义奖品🧾",
		" \t QQ_音-乐　月\r\n卡\t ", "未知分类-音乐", "\u00a0IİΣ\u2003", "每\u00a0月", "重\u2003复",
		"\xff", "\xff_\xfe", "\xe6_\x9c_\xac月", "\xe6\x9c_\xac月", "A\x00B", "-\t　_\r\n",
	}
	check := func(text string) {
		t.Helper()
		if got, want := normalizeExchangeSeriesText(text), legacyNormalizeExchangeSeriesText(text); got != want {
			t.Fatalf("normalization order/bytes changed for %q: got %q want %q", text, got, want)
		}
	}
	for _, text := range values {
		check(text)
	}
	rng := rand.New(rand.NewSource(20261228))
	for range 10000 {
		var text strings.Builder
		for range rng.Intn(16) {
			if rng.Intn(3) == 0 {
				text.WriteByte(byte(rng.Intn(256)))
			} else {
				text.WriteString(values[rng.Intn(len(values))])
			}
		}
		check(text.String())
	}
}

func TestExchangeCanonicalSeriesNormalizationDoesNotAllocate(t *testing.T) {
	for _, text := range []string{"", "音乐类会员", "视频类会员", "qq音乐月卡", "全国通用流量权益"} {
		if got := testing.AllocsPerRun(1000, func() {
			if normalized := normalizeExchangeSeriesText(text); normalized != text {
				t.Fatal("canonical series changed")
			}
		}); got != 0 {
			t.Fatalf("canonical series %q allocated %.1f times", text, got)
		}
	}
}

func FuzzExchangeSeriesNormalizationMatchesLegacy(f *testing.F) {
	for _, seed := range []string{"", "QQ音乐月卡", "视频类会员", " QQ_音-乐　月卡 ", "\xff_\xfe", "\xe6_\x9c_\xac月", "IİΣ\u00a0"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if got, want := normalizeExchangeSeriesText(text), legacyNormalizeExchangeSeriesText(text); got != want {
			t.Fatalf("normalization differs for %q: got %q want %q", text, got, want)
		}
	})
}
