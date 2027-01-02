package services

import "caiyun/internal/models"

const exchangeCandidateSeriesMemoSlots = 8

// Mirror every input read by exchangeMonthlySeriesForProduct. Product identity
// is deliberately absent: each task's product snapshot is still read afresh.
type exchangeCandidateSeriesSource struct {
	category  string
	prizeName string
}

type exchangeCandidateSeriesMemoEntry struct {
	source exchangeCandidateSeriesSource
	series exchangeMonthlySeries
}

// Classification reuse is bounded and invocation-local. It caches neither
// products nor historical receipts, and it never skips their fresh reads.
// Match raw inputs, not normalized keys: aliases may have different labels.
// Returning values retains immutable snapshots without a heap-backed arena.
type exchangeCandidateSeriesMemo struct {
	entries [exchangeCandidateSeriesMemoSlots]exchangeCandidateSeriesMemoEntry
	used    int
}

func (m *exchangeCandidateSeriesMemo) get(product *models.Product, prizeName string) exchangeMonthlySeries {
	source := exchangeCandidateSeriesSource{prizeName: prizeName}
	if product != nil {
		source.category = product.Category
	}
	for i := 0; i < m.used; i++ {
		if m.entries[i].source == source {
			return m.entries[i].series
		}
	}
	series := exchangeMonthlySeriesForProduct(product, prizeName)
	if m.used < len(m.entries) {
		m.entries[m.used] = exchangeCandidateSeriesMemoEntry{source: source, series: series}
		m.used++
	}
	return series
}
