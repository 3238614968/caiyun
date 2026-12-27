package repository

import (
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Keep an owned, contiguous snapshot instead of one []any per owner/rule pair.
// Build still uses GORM's dialect-aware bindings, never interpolated identifiers.
type monthlyGuardScopePairs struct{ scopes []ExchangeRecordScope }

func newMonthlyGuardScopePairs(scopes []ExchangeRecordScope) monthlyGuardScopePairs {
	return monthlyGuardScopePairs{scopes: slices.Clone(scopes)}
}

func (p monthlyGuardScopePairs) Build(builder clause.Builder) {
	if len(p.scopes) == 0 {
		_, _ = builder.WriteString("(NULL)")
		return
	}
	if statement, ok := builder.(*gorm.Statement); ok {
		// Preserve existing bindings and leave room for both values per scope
		// plus the following month bounds. These are capacity hints only.
		statement.Vars = slices.Grow(statement.Vars, 2*len(p.scopes)+2)
		// MySQL's ((?,?),(?,?)) shape needs 6*n+1 additional bytes. Other
		// dialects still bind through AddVar and may grow beyond this hint.
		statement.SQL.Grow(6*len(p.scopes) + 1)
	}
	_ = builder.WriteByte('(')
	// GORM's AddVar copies the individual values into Statement.Vars. Reuse
	// only this temporary pair array; each bound value remains independent.
	var pair [2]any
	for i, scope := range p.scopes {
		if i > 0 {
			_ = builder.WriteByte(',')
		}
		_ = builder.WriteByte('(')
		pair[0], pair[1] = scope.UserID, scope.RuleID
		builder.AddVar(builder, pair[:]...)
		_ = builder.WriteByte(')')
	}
	_ = builder.WriteByte(')')
}
