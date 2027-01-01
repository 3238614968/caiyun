package dbmigrate

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

func TestRunEmbeddedMySQLIntegrationPreservesHistoricalNewlineRecord(t *testing.T) {
	if os.Getenv("CAIYUN_MYSQL_INTEGRATION") != "1" {
		t.Skip("set CAIYUN_MYSQL_INTEGRATION=1 to run MySQL integration tests")
	}

	// All fixture edits below are confined to a newly created disposable DB.
	admin := openMySQLIntegrationDB(t, mysqlIntegrationDSN(t, ""))
	dbName := fmt.Sprintf("caiyun_checksum_it_%d", time.Now().UnixNano())
	if err := admin.Exec("CREATE DATABASE `" + dbName + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = admin.Exec("DROP DATABASE `" + dbName + "`").Error
		if sqlDB, err := admin.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	db := openMySQLIntegrationDB(t, mysqlIntegrationDSN(t, dbName))
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	ctx := t.Context()
	quiet := log.New(io.Discard, "", 0)
	if err := RunEmbedded(ctx, db, quiet); err != nil {
		t.Fatalf("fresh database migration: %v", err)
	}
	fresh, err := findMigrationRecord(ctx, db, websocketDeliveryVersion)
	if err != nil || fresh == nil {
		t.Fatalf("load fresh migration record: record=%+v err=%v", fresh, err)
	}
	if fresh.Checksum != websocketDeliveryLFChecksum || fresh.Dirty {
		t.Fatalf("fresh database must record canonical bytes: %+v", fresh)
	}

	t.Run("empty pre-tracking checksum still backfills once", func(t *testing.T) {
		if err := db.Model(&schemaMigrationRecord{}).Where("version = ?", websocketDeliveryVersion).Update("checksum", "").Error; err != nil {
			t.Fatal(err)
		}
		if err := RunEmbedded(ctx, db, quiet); err != nil {
			t.Fatal(err)
		}
		after, err := findMigrationRecord(ctx, db, websocketDeliveryVersion)
		if err != nil || after == nil {
			t.Fatalf("load backfilled record: record=%+v err=%v", after, err)
		}
		if after.Checksum != websocketDeliveryLFChecksum || after.Dirty || !after.AppliedAt.Equal(fresh.AppliedAt) {
			t.Fatalf("empty checksum backfill changed historical state: %+v", after)
		}
	})

	if err := db.Model(&schemaMigrationRecord{}).Where("version = ?", websocketDeliveryVersion).
		Updates(map[string]interface{}{"checksum": websocketDeliveryLegacyChecksum, "description": "historical fixture description"}).Error; err != nil {
		t.Fatal(err)
	}
	// Model an upgrade with a genuinely pending later migration. Its source
	// stays unchanged; only the disposable fixture loses the column and record.
	const pendingVersion = "026_product_restock_time"
	if err := db.Exec("ALTER TABLE `products` DROP COLUMN `restock_time`").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("version = ?", pendingVersion).Delete(&schemaMigrationRecord{}).Error; err != nil {
		t.Fatal(err)
	}
	before := checksumCompatibilityHistory(t, db)
	// Re-executing 013 would drop this routine. The later pending migration
	// uses a different helper, so it must not touch this sentinel.
	if _, err := sqlDB.ExecContext(ctx, "CREATE PROCEDURE `AddColumnIfNotExists`() SELECT 1"); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := RunEmbedded(ctx, db, log.New(&output, "", 0)); err != nil {
		t.Fatalf("upgrade with verified historical checksum: %v", err)
	}
	after := checksumCompatibilityHistory(t, db)
	if len(after) != len(before)+1 || !reflect.DeepEqual(after[:len(before)], before) {
		t.Fatalf("applied migration history was changed: before=%+v after=%+v", before, after)
	}
	pendingContent, err := migrationFS.ReadFile("sql/" + pendingVersion + ".sql")
	if err != nil {
		t.Fatal(err)
	}
	latest := after[len(after)-1]
	var restockTimeColumnCount int64
	if err := db.Raw(
		"SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?",
		"products", "restock_time",
	).Scan(&restockTimeColumnCount).Error; err != nil {
		t.Fatalf("check later migration column: %v", err)
	}
	if latest.Version != pendingVersion || latest.Dirty || latest.Checksum != migrationChecksum(pendingContent) || restockTimeColumnCount != 1 {
		t.Fatalf("later migration did not complete normally: record=%+v restock_time columns=%d", latest, restockTimeColumnCount)
	}
	if !strings.Contains(output.String(), "数据库迁移历史换行兼容: "+websocketDeliveryVersion) ||
		strings.Contains(output.String(), "数据库迁移开始: "+websocketDeliveryVersion) {
		t.Fatalf("expected compatibility audit without replay: %s", output.String())
	}
	var sentinelCount int64
	if err := db.Raw("SELECT COUNT(*) FROM information_schema.routines WHERE routine_schema = DATABASE() AND routine_name = 'AddColumnIfNotExists'").Scan(&sentinelCount).Error; err != nil {
		t.Fatal(err)
	}
	if sentinelCount != 1 {
		t.Fatal("historical migration SQL was replayed")
	}
	if err := RunEmbedded(ctx, db, quiet); err != nil {
		t.Fatalf("repeat upgrade: %v", err)
	}
	if repeated := checksumCompatibilityHistory(t, db); !reflect.DeepEqual(repeated, after) {
		t.Fatalf("repeat upgrade changed history: got=%+v want=%+v", repeated, after)
	}

	for _, tc := range []struct {
		name, version, checksum, wantErr string
		dirty                            bool
	}{
		{name: "dirty historical record", version: websocketDeliveryVersion, checksum: websocketDeliveryLegacyChecksum, dirty: true, wantErr: "marked dirty"},
		{name: "unknown checksum", version: websocketDeliveryVersion, checksum: strings.Repeat("0", 64), wantErr: "checksum mismatch"},
		{name: "other version cannot reuse the pair", version: "014_exchange_task_operation_id", checksum: websocketDeliveryLegacyChecksum, wantErr: "checksum mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original, err := findMigrationRecord(ctx, db, tc.version)
			if err != nil || original == nil {
				t.Fatalf("load fixture record: record=%+v err=%v", original, err)
			}
			t.Cleanup(func() {
				if err := db.Model(&schemaMigrationRecord{}).Where("version = ?", tc.version).
					Updates(map[string]interface{}{"checksum": original.Checksum, "dirty": original.Dirty}).Error; err != nil {
					t.Error(err)
				}
			})
			if err := db.Model(&schemaMigrationRecord{}).Where("version = ?", tc.version).
				Updates(map[string]interface{}{"checksum": tc.checksum, "dirty": tc.dirty}).Error; err != nil {
				t.Fatal(err)
			}
			before := checksumCompatibilityHistory(t, db)
			err = RunEmbedded(ctx, db, quiet)
			if err == nil || !strings.Contains(err.Error(), tc.version) || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want version %s and %q", err, tc.version, tc.wantErr)
			}
			if got := checksumCompatibilityHistory(t, db); !reflect.DeepEqual(got, before) {
				t.Fatalf("rejected migration changed history: got=%+v want=%+v", got, before)
			}
		})
	}
}

func checksumCompatibilityHistory(t *testing.T, db *gorm.DB) []schemaMigrationRecord {
	t.Helper()
	var records []schemaMigrationRecord
	if err := db.Order("version ASC").Find(&records).Error; err != nil {
		t.Fatal(err)
	}
	return records
}
