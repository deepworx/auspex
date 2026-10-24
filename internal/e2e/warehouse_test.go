package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	datav3 "github.com/envoyproxy/go-control-plane/envoy/data/accesslog/v3"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/deepworx/auspex/internal/config"
	"github.com/deepworx/auspex/internal/harness"
)

const warehouseDoc = "../../docs/warehouse.md"

func TestDocumentedTTLRecipeChangesRetention(t *testing.T) {
	t.Parallel()
	ch := harness.SharedClickHouse(t)
	db := ch.CreateDatabase(t)
	if err := ch.ApplySchema(db); err != nil {
		t.Fatalf("apply schema: %v", err)
	}

	runRecipe(t, ch, recipe(t, "ttl", strings.NewReplacer("auspex.", db+".")))

	ttl := ch.QueryStrings(t,
		"SELECT extract(create_table_query, 'TTL (.*) SETTINGS') FROM system.tables WHERE database = ? AND name = 'access_logs_local'", db)
	if len(ttl) != 1 || ttl[0] != "toDate(timestamp) + toIntervalDay(30)" {
		t.Fatalf("TTL = %q, want 30 days", ttl)
	}
}

func TestDocumentedGrantsSufficeForWriting(t *testing.T) {
	t.Parallel()
	ch := harness.SharedClickHouse(t)
	user := fmt.Sprintf("auspex_writer_%d", time.Now().UnixNano())
	password := "writer-test-password"
	t.Cleanup(func() { _ = ch.Exec(t.Context(), "DROP USER IF EXISTS "+user) })

	runRecipe(t, ch, recipe(t, "grants", strings.NewReplacer(
		"auspex_writer", user,
		"<password>", password,
	)))

	h := harness.New(t, harness.WithConfig(func(cfg *config.Config, dir string) {
		passwordFile := filepath.Join(dir, "writer-password")
		if err := os.WriteFile(passwordFile, []byte(password), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg.ClickHouse.Username = user
		cfg.ClickHouse.PasswordFile = passwordFile
	}))
	stream := h.OpenStream(t, harness.Identifier{NodeID: "gw", NodeCluster: "envoy-default", LogName: "auspex"})
	stream.SendHTTP(t, &datav3.HTTPAccessLogEntry{
		CommonProperties: &datav3.AccessLogCommon{
			StartTime:               timestamppb.New(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)),
			DownstreamRemoteAddress: harness.SocketAddress("203.0.113.7", 41234),
		},
	})

	h.AwaitCount(t, 1, "SELECT count() FROM auspex.access_logs WHERE cluster = ?", h.Cluster)
}

// recipe returns the SQL block that follows the `<!-- recipe: name -->`
// marker in the warehouse doc, so tests run exactly what operators read.
func recipe(t *testing.T, name string, adapt *strings.Replacer) string {
	t.Helper()
	data, err := os.ReadFile(warehouseDoc)
	if err != nil {
		t.Fatalf("read %s: %v", warehouseDoc, err)
	}
	_, after, ok := strings.Cut(string(data), "<!-- recipe: "+name+" -->")
	if !ok {
		t.Fatalf("%s has no recipe %q", warehouseDoc, name)
	}
	_, after, ok = strings.Cut(after, "```sql\n")
	if !ok {
		t.Fatalf("recipe %q has no sql block", name)
	}
	sql, _, ok := strings.Cut(after, "```")
	if !ok {
		t.Fatalf("recipe %q has an unterminated sql block", name)
	}
	return adapt.Replace(sql)
}

func runRecipe(t *testing.T, ch *harness.ClickHouse, sql string) {
	t.Helper()
	for stmt := range strings.SplitSeq(sql, ";") {
		if stmt = strings.TrimSpace(stmt); stmt == "" {
			continue
		}
		if err := ch.Exec(t.Context(), stmt); err != nil {
			t.Fatalf("recipe statement %q: %v", stmt, err)
		}
	}
}
