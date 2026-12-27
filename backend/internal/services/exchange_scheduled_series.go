package services

const exchangeScheduledSeriesLocalScopes = 8

type exchangeScheduledSeriesEntry struct {
	series string
	prize  string
}

// Two series per paired scope are common. Keep those entries contiguous, with
// one shared overflow map rather than a map allocation for every account.
type exchangeScheduledSeriesScope [2]exchangeScheduledSeriesEntry

type exchangeScheduledSeriesTable struct {
	scopes   []exchangeScheduledSeriesScope
	overflow map[monthlySeriesGuardKey]string
}

// Callers only pass nonempty series and invocation-local scope indexes.
// A nil scopes slice selects the original lazy map behavior for blocked/mixed
// histories, where eagerly reserving every scope would waste memory.
func (t *exchangeScheduledSeriesTable) lookup(key monthlySeriesGuardKey) (string, bool) {
	if t.scopes != nil {
		for _, entry := range t.scopes[key.scope] {
			if entry.series == key.series {
				return entry.prize, true
			}
		}
	}
	prize, exists := t.overflow[key]
	return prize, exists
}

// remember follows a lookup miss, after the candidate passes its history
// guard. The caller creates the shared map, keeping its small initial storage
// stack-eligible. Store the prize value now, not a mutable task pointer.
func (t *exchangeScheduledSeriesTable) remember(key monthlySeriesGuardKey, prize string) {
	if t.scopes != nil {
		entries := &t.scopes[key.scope]
		for i := range entries {
			if entries[i].series == "" {
				entries[i] = exchangeScheduledSeriesEntry{series: key.series, prize: prize}
				return
			}
		}
	}
	t.overflow[key] = prize
}
