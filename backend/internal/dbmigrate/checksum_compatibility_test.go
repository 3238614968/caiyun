package dbmigrate

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// Keep expected values independent of the production compatibility predicate.
const (
	websocketDeliveryVersion        = "013_websocket_delivery"
	websocketDeliveryLFChecksum     = "931085377dfff202958e5f9eb384f1eb857a3028c5c71a1a28fd9b4246b8fba9"
	websocketDeliveryLegacyChecksum = "ccef410de82d6bd2412e6869def9eca9a488d8cb977f5e7c33dc5ee511dc6a48"
)

func TestWebsocketDeliveryCanonicalResourceRemainsUnchanged(t *testing.T) {
	content, err := migrationFS.ReadFile("sql/013_websocket_delivery.sql")
	if err != nil {
		t.Fatal(err)
	}
	if len(content) != 2443 || bytes.Contains(content, []byte{'\r'}) || bytes.Count(content, []byte{'\n'}) != 36 {
		t.Fatalf("canonical SQL byte representation changed: bytes=%d CR=%d LF=%d", len(content), bytes.Count(content, []byte{'\r'}), bytes.Count(content, []byte{'\n'}))
	}
	if got := migrationChecksum(content); got != websocketDeliveryLFChecksum {
		t.Fatalf("canonical SQL checksum = %s, want %s; do not edit an applied migration", got, websocketDeliveryLFChecksum)
	}
}

func TestValidateAppliedMigrationHistoricalChecksumCompatibility(t *testing.T) {
	changedChecksum := migrationChecksum([]byte("-- unapproved migration content\nSELECT 1;\n"))
	cases := []struct {
		name     string
		version  string
		applied  string
		embedded string
		dirty    bool
		wantErr  string
	}{
		{name: "canonical record", version: websocketDeliveryVersion, applied: websocketDeliveryLFChecksum, embedded: websocketDeliveryLFChecksum},
		{name: "verified historical record", version: websocketDeliveryVersion, applied: websocketDeliveryLegacyChecksum, embedded: websocketDeliveryLFChecksum},
		{name: "ordinary exact match remains supported", version: "999_unit", applied: changedChecksum, embedded: changedChecksum},
		{name: "unknown applied checksum", version: websocketDeliveryVersion, applied: changedChecksum, embedded: websocketDeliveryLFChecksum, wantErr: "checksum mismatch"},
		{name: "changed embedded SQL with historical record", version: websocketDeliveryVersion, applied: websocketDeliveryLegacyChecksum, embedded: changedChecksum, wantErr: "checksum mismatch"},
		{name: "changed embedded SQL with canonical record", version: websocketDeliveryVersion, applied: websocketDeliveryLFChecksum, embedded: changedChecksum, wantErr: "checksum mismatch"},
		{name: "other migration cannot reuse historical pair", version: "014_exchange_task_operation_id", applied: websocketDeliveryLegacyChecksum, embedded: websocketDeliveryLFChecksum, wantErr: "checksum mismatch"},
		{name: "unknown version cannot reuse historical pair", version: "999_unit", applied: websocketDeliveryLegacyChecksum, embedded: websocketDeliveryLFChecksum, wantErr: "checksum mismatch"},
		{name: "empty version cannot reuse historical pair", applied: websocketDeliveryLegacyChecksum, embedded: websocketDeliveryLFChecksum, wantErr: "checksum mismatch"},
		{name: "reverse pair is not approved", version: websocketDeliveryVersion, applied: websocketDeliveryLFChecksum, embedded: websocketDeliveryLegacyChecksum, wantErr: "checksum mismatch"},
		{name: "uppercase is not an approved recorded value", version: websocketDeliveryVersion, applied: strings.ToUpper(websocketDeliveryLegacyChecksum), embedded: websocketDeliveryLFChecksum, wantErr: "checksum mismatch"},
		{name: "recorded whitespace is not removed", version: websocketDeliveryVersion, applied: websocketDeliveryLegacyChecksum + " ", embedded: websocketDeliveryLFChecksum, wantErr: "checksum mismatch"},
		{name: "truncated recorded value is not approved", version: websocketDeliveryVersion, applied: websocketDeliveryLegacyChecksum[:63], embedded: websocketDeliveryLFChecksum, wantErr: "checksum mismatch"},
		{name: "missing embedded digest is not approved", version: websocketDeliveryVersion, applied: websocketDeliveryLegacyChecksum, wantErr: "checksum mismatch"},
		{name: "dirty historical record", version: websocketDeliveryVersion, applied: websocketDeliveryLegacyChecksum, embedded: websocketDeliveryLFChecksum, dirty: true, wantErr: "marked dirty"},
		{name: "dirty canonical record", version: websocketDeliveryVersion, applied: websocketDeliveryLFChecksum, embedded: websocketDeliveryLFChecksum, dirty: true, wantErr: "marked dirty"},
		{name: "dirty empty record cannot be backfilled", version: websocketDeliveryVersion, embedded: websocketDeliveryLFChecksum, dirty: true, wantErr: "marked dirty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			record := schemaMigrationRecord{
				Version: tc.version, Description: "original historical description", Checksum: tc.applied, Dirty: tc.dirty,
				AppliedAt: time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC),
			}
			before := record
			// A nonempty recorded digest must never require a DB write. A nil DB
			// also catches any attempt to rewrite/backfill a historical digest.
			err := validateAppliedMigration(t.Context(), nil, &record, tc.version, "new description", tc.embedded)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want %q", err, tc.wantErr)
			}
			if record != before {
				t.Fatalf("historical record changed: got %+v, want %+v", record, before)
			}
		})
	}
}

func TestValidateAppliedMigrationRejectsMissingRecord(t *testing.T) {
	err := validateAppliedMigration(t.Context(), nil, nil, websocketDeliveryVersion, "websocket delivery", websocketDeliveryLFChecksum)
	if err == nil || !strings.Contains(err.Error(), "record is nil") {
		t.Fatalf("error = %v, want missing record", err)
	}
}

func TestMigrationChecksumStillUsesExactRawBytes(t *testing.T) {
	// This is a synthetic string literal, not a candidate historical resource.
	// Normalizing line endings inside SQL strings can change stored data.
	lf := []byte("SELECT 'first\nsecond';\n")
	crlf := []byte("SELECT 'first\r\nsecond';\r\n")
	if migrationChecksum(lf) == migrationChecksum(crlf) {
		t.Fatal("migration checksums must not normalize line endings")
	}
	if matchesVerifiedHistoricalChecksum("999_unit", migrationChecksum(crlf), migrationChecksum(lf)) {
		t.Fatal("unverified newline differences must not qualify for historical compatibility")
	}
}
