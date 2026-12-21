package nativeengine

import (
	"database/sql"
	"fmt"
	"os"
	"runtime"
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

// Read the buffer counters from the disposable cluster only. The profile
// has no other databases under load. Database size includes indexes and TOAST.
func logBufferUsage(t *testing.T, db *sql.DB, round int) {
	t.Helper()
	var used, capacity, size int64
	err := db.QueryRowContext(t.Context(), `SELECT buffers_used::bigint*block,
 (buffers_used::bigint+buffers_unused)*block, pg_database_size(current_database())
 FROM public.pg_buffercache_summary(), (SELECT current_setting('block_size')::bigint AS block) b`).Scan(&used, &capacity, &size)
	if err != nil || used <= 0 || used > capacity || size <= 0 {
		t.Fatalf("invalid buffer counters %d/%d, db=%d: %v", used, capacity, size, err)
	}
	// Force collection only in the accelerated diagnostic. Never inject
	// stop-the-world work between windows of the latency benchmark.
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	t.Logf("buffers_round=%d used_kib=%d capacity_kib=%d database_kib=%d live_heap_kib=%d",
		round, used/1024, capacity/1024, size/1024, m.HeapAlloc/1024)
}

// Sum proportional set size (PSS), not RSS. Each shared page is divided
// among its mappings. The Linux jobs own a dedicated PostgreSQL cluster.
func logLoadMemory(t *testing.T, db *sql.DB, round int, profile bool) {
	t.Helper()
	if profile {
		logBufferUsage(t, db, round)
		if runtime.GOOS != "linux" {
			return // Only the database and Go counters are portable.
		}
	}
	read := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	value := func(data, key string) int64 {
		n, err := procValue(data, key)
		if err != nil || n < 0 || (n == 0 && (key == "Pss" || key == "PPid")) {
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
		var total, anon, file, shmem int64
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
			text := string(body)
			total += value(text, "Pss")
			if profile {
				anon += value(text, "Pss_Anon")
				file += value(text, "Pss_File")
				shmem += value(text, "Pss_Shmem")
			}
		}
		current := append([]string{server}, strings.Fields(read(children))...)
		if !readAll || !slices.Equal(pids, current) {
			continue
		}
		t.Logf("memory_round=%d go_pss_kib=%d pg_pss_kib=%d pg_processes=%d",
			round, value(read("/proc/self/smaps_rollup"), "Pss"), total, len(pids))
		if profile {
			// Each procfs counter is truncated to KiB independently.
			if delta := total - (anon + file + shmem); delta < 0 || delta > 3*int64(len(pids)) {
				t.Fatalf("inconsistent PostgreSQL PSS, difference %d KiB", delta)
			}
			t.Logf("pg_round=%d anon_kib=%d file_kib=%d shared_kib=%d", round, anon, file, shmem)
		}
		return
	}
	t.Fatal("could not take a consistent sample of PostgreSQL processes")
}

func TestLoadMemoryFields(t *testing.T) {
	input := "Rss: 98 kB\nPss_Dirty: 30 kB\nPss: 51 kB\nPss_Shmem: 0 kB\nSwapPss: 12 kB\n"
	if got, err := procValue(input, "Pss_Shmem"); err != nil || got != 0 {
		t.Fatal("idle process should allow zero shared memory")
	}
	if got, err := procValue(input, "Pss"); err != nil || got != 51 {
		t.Fatalf("PSS=%d, err=%v", got, err)
	}
	for _, text := range []string{"SwapPss: 20 kB", "Pss:", "Pss: invalid"} {
		if _, err := procValue(text, "Pss"); err == nil {
			t.Fatal("invalid memory reading accepted")
		}
	}
}
