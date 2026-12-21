package nativeengine

import (
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func procValue(body, key string) (int64, error) {
	for _, line := range strings.Split(body, "\n") {
		if fields := strings.Fields(line); len(fields) >= 2 && fields[0] == key+":" {
			return strconv.ParseInt(fields[1], 10, 64)
		}
	}
	return 0, fmt.Errorf("missing %s in procfs", key)
}

// Sum proportional set size (PSS), not RSS. Each shared page is divided
// among its mappings. The hourly job owns a dedicated PostgreSQL cluster.
func logLoadMemory(t *testing.T, db *sql.DB, round int) {
	t.Helper()
	read := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	value := func(data, key string) int64 {
		n, err := procValue(data, key)
		if err != nil || n <= 0 {
			t.Fatalf("invalid %s in procfs: %d (%v)", key, n, err)
		}
		return n
	}
	var backend int
	if err := db.QueryRowContext(t.Context(), "SELECT pg_backend_pid()").Scan(&backend); err != nil {
		t.Fatal(err)
	}
	server := strconv.FormatInt(value(read(fmt.Sprintf("/proc/%d/status", backend)), "PPid"), 10)
	if strings.TrimSpace(read("/proc/"+server+"/comm")) != "postgres" {
		t.Fatal("expected a local PostgreSQL cluster")
	}
	children := "/proc/" + server + "/task/" + server + "/children"
	for range 5 {
		pids := append([]string{server}, strings.Fields(read(children))...)
		var total int64
		readAll := true
		for _, pid := range pids {
			body, err := os.ReadFile("/proc/" + pid + "/smaps_rollup")
			if os.IsNotExist(err) {
				readAll = false
				break // a short-lived worker exited, sample the group again
			}
			if err != nil {
				t.Fatal(err)
			}
			total += value(string(body), "Pss")
		}
		current := append([]string{server}, strings.Fields(read(children))...)
		if !readAll || !slices.Equal(pids, current) {
			continue
		}
		t.Logf("memory_round=%d go_pss_kib=%d pg_pss_kib=%d pg_processes=%d",
			round, value(read("/proc/self/smaps_rollup"), "Pss"), total, len(pids))
		return
	}
	t.Fatal("could not take a consistent sample of PostgreSQL processes")
}

func TestLoadMemoryFields(t *testing.T) {
	input := "Rss: 98 kB\nPss_Dirty: 30 kB\nPss: 51 kB\nSwapPss: 12 kB\n"
	if got, err := procValue(input, "Pss"); err != nil || got != 51 {
		t.Fatalf("PSS=%d, err=%v", got, err)
	}
	for _, text := range []string{"SwapPss: 20 kB", "Pss:", "Pss: invalid"} {
		if _, err := procValue(text, "Pss"); err == nil {
			t.Fatal("invalid memory reading accepted")
		}
	}
}
