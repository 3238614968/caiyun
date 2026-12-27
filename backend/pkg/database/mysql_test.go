package database

import (
	"strings"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
)

func TestMySQLDSNPreservesDatabaseNameAndConnectionSettings(t *testing.T) {
	for _, address := range []struct{ host, want string }{
		{"127.0.0.1", "127.0.0.1:3307"}, {"::1", "[::1]:3307"}, {"[::1]", "[::1]:3307"},
		{"fe80::1%fixture", "[fe80::1%fixture]:3307"}, {"[fe80::1%fixture]", "[fe80::1%fixture]:3307"},
		{"database.internal", "database.internal:3307"},
	} {
		for _, name := range []string{"caiyun_fixture", "caiyun%prod", "caiyun%2Fprod", "fixture with space", "fixture_中文", "fixture?query", "fixture/part"} {
			config := Config{Host: address.host, Port: "3307", User: "fixture-user", Password: "fixture-not-a-secret@:/?%", DBName: name}
			parsed, err := mysqldriver.ParseDSN(mysqlDSN(config))
			if err != nil {
				t.Fatalf("driver could not parse the formatted fixture DSN: %v", err)
			}
			if parsed.DBName != name || parsed.User != config.User || parsed.Passwd != config.Password {
				t.Fatal("database name or fixture credentials changed during DSN round trip")
			}
			if parsed.Net != "tcp" || parsed.Addr != address.want || !parsed.ParseTime || parsed.Loc != time.Local || !strings.Contains(parsed.FormatDSN(), "charset=utf8mb4") {
				t.Fatal("connection transport, charset or time conversion settings changed")
			}
			if parsed.Timeout != 10*time.Second || parsed.ReadTimeout != 30*time.Second || parsed.WriteTimeout != 30*time.Second {
				t.Fatal("connection/read/write timeouts changed")
			}
		}
	}
}
