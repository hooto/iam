// Copyright 2014 Eryx <evorui at gmail dot com>, All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package password

import (
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestConcurrencyForMemory(t *testing.T) {
	const mib = uint64(1 << 20)
	tests := []struct {
		name  string
		avail uint64
		want  int
	}{
		{name: "zero bytes", avail: 0, want: 1},
		{name: "below reserve 28 MiB", avail: 28 * mib, want: 1},
		{name: "just below 2 slots 71 MiB", avail: 71 * mib, want: 1},
		{name: "exact 1 slot 72 MiB", avail: 72 * mib, want: 1},
		{name: "just below 2 slots 111 MiB", avail: 111 * mib, want: 1},
		{name: "exact 2 slots 112 MiB", avail: 112 * mib, want: 2},
		{name: "exact 3 slots 152 MiB", avail: 152 * mib, want: 3},
		{name: "exact 4 slots 192 MiB", avail: 192 * mib, want: 4},
		{name: "exact 5 slots 232 MiB", avail: 232 * mib, want: 5},
		{name: "exact 6 slots 272 MiB", avail: 272 * mib, want: 6},
		{name: "512 MiB capped at 6", avail: 512 * mib, want: 6},
		{name: "16 GiB capped at 6", avail: 16 * 1024 * mib, want: 6},
		{name: "max uint64 capped at 6", avail: math.MaxUint64, want: 6},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := concurrencyForMemory(tc.avail); got != tc.want {
				t.Fatalf("concurrencyForMemory(%d) = %d, want %d", tc.avail, got, tc.want)
			}
		})
	}
}

func runConcurrentWave(t *testing.T, lim *scryptLimiter, workers int, hold time.Duration) int {
	t.Helper()
	var (
		cur  atomic.Int64
		peak atomic.Int64
		wg   sync.WaitGroup
	)
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			release := lim.acquire()
			n := cur.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(hold)
			cur.Add(-1)
			release()
			// Calling release twice must be a safe no-op.
			release()
		}()
	}
	wg.Wait()
	return int(peak.Load())
}

func TestScryptLimiterConcurrencyCap(t *testing.T) {
	const mib = uint64(1 << 20)
	tests := []struct {
		name  string
		avail uint64
		ok    bool
		want  int
	}{
		{name: "unknown memory defaults to 1", avail: 0, ok: false, want: 1},
		{name: "low memory cap 1", avail: 28 * mib, ok: true, want: 1},
		{name: "cap 2", avail: 112 * mib, ok: true, want: 2},
		{name: "cap 4", avail: 192 * mib, ok: true, want: 4},
		{name: "cap 6", avail: 512 * mib, ok: true, want: 6},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			lim := newScryptLimiter(func() (uint64, bool) {
				return tc.avail, tc.ok
			}, time.Now, time.Second)

			got := runConcurrentWave(t, lim, 12, 20*time.Millisecond)
			if got != tc.want {
				t.Fatalf("peak concurrency = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestScryptLimiterDynamicResize(t *testing.T) {
	const mib = uint64(1 << 20)

	t.Run("idle re-evaluation", func(t *testing.T) {
		var avail atomic.Uint64
		avail.Store(28 * mib)

		lim := newScryptLimiter(func() (uint64, bool) {
			return avail.Load(), true
		}, time.Now, time.Hour)

		if got := runConcurrentWave(t, lim, 8, 15*time.Millisecond); got != 1 {
			t.Fatalf("initial peak = %d, want 1", got)
		}

		avail.Store(512 * mib)
		if got := runConcurrentWave(t, lim, 12, 25*time.Millisecond); got != 6 {
			t.Fatalf("scaled-up peak = %d, want 6", got)
		}

		avail.Store(20 * mib)
		if got := runConcurrentWave(t, lim, 8, 15*time.Millisecond); got != 1 {
			t.Fatalf("scaled-down peak = %d, want 1", got)
		}
	})

	t.Run("sustained load tighten and expand", func(t *testing.T) {
		var (
			clockMu sync.Mutex
			now     = time.Unix(1000, 0)
			avail   atomic.Uint64
		)
		getNow := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}
		advance := func(d time.Duration) {
			clockMu.Lock()
			now = now.Add(d)
			clockMu.Unlock()
		}

		// Start with enough memory for 4 slots.
		avail.Store(192 * mib)
		lim := newScryptLimiter(func() (uint64, bool) {
			return avail.Load(), true
		}, getNow, 2*time.Second)

		r1 := lim.acquire()
		r2 := lim.acquire()
		defer r1()
		defer r2()

		// Advance past refreshInterval and tighten available memory below 1 extra slot.
		advance(3 * time.Second)
		avail.Store(40 * mib)

		acquired := make(chan func(), 1)
		go func() {
			acquired <- lim.acquire()
		}()

		select {
		case rel := <-acquired:
			rel()
			t.Fatal("expected acquire to block after tightening memory under load")
		case <-time.After(40 * time.Millisecond):
		}

		// Advance past refreshInterval and free enough memory for extra slots.
		advance(3 * time.Second)
		avail.Store(200 * mib)

		// Trigger refreshActiveLocked via a concurrent acquire attempt.
		r3 := lim.acquire()
		defer r3()

		select {
		case rel := <-acquired:
			rel()
		case <-time.After(500 * time.Millisecond):
			t.Fatal("expected blocked acquire to proceed after memory expanded")
		}
	})
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestParseMountInfoCgroup(t *testing.T) {
	tests := []struct {
		name      string
		content   string
		missing   bool
		wantV2    *cgroupMount
		wantV1Mem *cgroupMount
	}{
		{
			name:    "docker cgroup v2 private ns",
			content: "123 110 0:28 /docker/abc123 /sys/fs/cgroup ro,nosuid,nodev,noexec,relatime - cgroup2 cgroup2 rw,nsdelegate,memory_recursiveprot\n",
			wantV2:  &cgroupMount{mountPoint: "/sys/fs/cgroup", mountRoot: "/docker/abc123"},
		},
		{
			name:    "docker cgroup v2 host ns",
			content: "29 22 0:25 / /sys/fs/cgroup rw,nosuid,nodev,noexec,relatime - cgroup2 cgroup2 rw\n",
			wantV2:  &cgroupMount{mountPoint: "/sys/fs/cgroup", mountRoot: "/"},
		},
		{
			name:      "docker cgroup v1 memory controller",
			content:   "88 77 0:31 /docker/abc123 /sys/fs/cgroup/memory ro,nosuid,nodev,noexec - cgroup cgroup rw,memory\n",
			wantV1Mem: &cgroupMount{mountPoint: "/sys/fs/cgroup/memory", mountRoot: "/docker/abc123"},
		},
		{
			name: "hybrid v1 and v2 mounts",
			content: "30 22 0:26 / /sys/fs/cgroup/unified rw,nosuid - cgroup2 cgroup2 rw\n" +
				"31 22 0:27 / /sys/fs/cgroup/cpu rw,nosuid - cgroup cgroup rw,cpu,cpuacct\n" +
				"32 22 0:28 /docker/xyz /sys/fs/cgroup/memory rw,nosuid - cgroup cgroup rw,memory\n",
			wantV2:    &cgroupMount{mountPoint: "/sys/fs/cgroup/unified", mountRoot: "/"},
			wantV1Mem: &cgroupMount{mountPoint: "/sys/fs/cgroup/memory", mountRoot: "/docker/xyz"},
		},
		{
			name:    "malformed lines ignored",
			content: "not enough fields -\n1 2 3 - cgroup2\n",
		},
		{
			name:    "missing file",
			missing: true,
		},
	}

	assertMount := func(t *testing.T, label string, got, want *cgroupMount) {
		t.Helper()
		if got == nil && want == nil {
			return
		}
		if got == nil || want == nil || *got != *want {
			t.Fatalf("%s = %+v, want %+v", label, got, want)
		}
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "mountinfo")
			if !tc.missing {
				writeFile(t, path, tc.content)
			}
			gotV2, gotV1 := parseMountInfoCgroup(path)
			assertMount(t, "v2", gotV2, tc.wantV2)
			assertMount(t, "v1Mem", gotV1, tc.wantV1Mem)
		})
	}
}

func TestStripCgroupMountRoot(t *testing.T) {
	tests := []struct {
		name      string
		cgroupRel string
		mountRoot string
		want      string
	}{
		{name: "root mount", cgroupRel: "/system.slice/app", mountRoot: "/", want: "system.slice/app"},
		{name: "exact match", cgroupRel: "/docker/id", mountRoot: "/docker/id", want: ""},
		{name: "nested subpath", cgroupRel: "/docker/id/sub", mountRoot: "/docker/id", want: "sub"},
		{name: "cgroupns private root", cgroupRel: "/", mountRoot: "/docker/id", want: ""},
		{name: "cgroupns private subpath", cgroupRel: "/child", mountRoot: "/docker/id", want: "child"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripCgroupMountRoot(tc.cgroupRel, tc.mountRoot); got != tc.want {
				t.Fatalf("stripCgroupMountRoot(%q, %q) = %q, want %q", tc.cgroupRel, tc.mountRoot, got, tc.want)
			}
		})
	}
}

func TestReadCgroupV2Available(t *testing.T) {
	tests := []struct {
		name      string
		mountRoot string
		setup     func(root, procFile string)
		wantAvail uint64
		wantOK    bool
	}{
		{
			name:      "finite limit",
			mountRoot: "/",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "0::/app\n")
				writeFile(t, filepath.Join(root, "app", "memory.max"), "268435456\n")
				writeFile(t, filepath.Join(root, "app", "memory.current"), "67108864\n")
			},
			wantAvail: 201326592,
			wantOK:    true,
		},
		{
			name:      "unlimited max",
			mountRoot: "/",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "0::/app\n")
				writeFile(t, filepath.Join(root, "app", "memory.max"), "max\n")
				writeFile(t, filepath.Join(root, "app", "memory.current"), "67108864\n")
			},
			wantOK: false,
		},
		{
			name:      "nested parent tighter limit",
			mountRoot: "/",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "0::/parent/child\n")
				writeFile(t, filepath.Join(root, "parent", "memory.max"), "100000000\n")
				writeFile(t, filepath.Join(root, "parent", "memory.current"), "60000000\n")
				writeFile(t, filepath.Join(root, "parent", "child", "memory.max"), "200000000\n")
				writeFile(t, filepath.Join(root, "parent", "child", "memory.current"), "10000000\n")
			},
			wantAvail: 40000000,
			wantOK:    true,
		},
		{
			name:      "current greater than max saturates to zero",
			mountRoot: "/",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "0::/app\n")
				writeFile(t, filepath.Join(root, "app", "memory.max"), "67108864\n")
				writeFile(t, filepath.Join(root, "app", "memory.current"), "80000000\n")
			},
			wantAvail: 0,
			wantOK:    true,
		},
		{
			name:      "reclaimable inactive_file subtracted",
			mountRoot: "/",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "0::/app\n")
				writeFile(t, filepath.Join(root, "app", "memory.max"), "268435456\n")
				writeFile(t, filepath.Join(root, "app", "memory.current"), "200000000\n")
				writeFile(t, filepath.Join(root, "app", "memory.stat"), "anon 40000000\ninactive_file 150000000\n")
			},
			wantAvail: 218435456,
			wantOK:    true,
		},
		{
			name:      "memory.high tighter than memory.max",
			mountRoot: "/",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "0::/app\n")
				writeFile(t, filepath.Join(root, "app", "memory.max"), "536870912\n")
				writeFile(t, filepath.Join(root, "app", "memory.high"), "200000000\n")
				writeFile(t, filepath.Join(root, "app", "memory.current"), "50000000\n")
			},
			wantAvail: 150000000,
			wantOK:    true,
		},
		{
			name:      "memory.max unlimited with finite memory.high",
			mountRoot: "/",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "0::/app\n")
				writeFile(t, filepath.Join(root, "app", "memory.max"), "max\n")
				writeFile(t, filepath.Join(root, "app", "memory.high"), "150000000\n")
				writeFile(t, filepath.Join(root, "app", "memory.current"), "30000000\n")
			},
			wantAvail: 120000000,
			wantOK:    true,
		},
		{
			name:      "cgroupns private bind-mounted root",
			mountRoot: "/docker/abc",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "0::/\n")
				writeFile(t, filepath.Join(root, "memory.max"), "268435456\n")
				writeFile(t, filepath.Join(root, "memory.current"), "68435456\n")
			},
			wantAvail: 200000000,
			wantOK:    true,
		},
		{
			name:      "missing files",
			mountRoot: "/",
			setup: func(root, procFile string) {
			},
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			root := filepath.Join(tmp, "cgroup")
			procFile := filepath.Join(tmp, "proc_self_cgroup")
			tc.setup(root, procFile)

			got, ok := readCgroupV2Available(root, tc.mountRoot, procFile)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (got=%d)", ok, tc.wantOK, got)
			}
			if ok && got != tc.wantAvail {
				t.Fatalf("avail = %d, want %d", got, tc.wantAvail)
			}
		})
	}
}

func TestReadCgroupV1Available(t *testing.T) {
	tests := []struct {
		name      string
		mountRoot string
		setup     func(root, procFile string)
		wantAvail uint64
		wantOK    bool
	}{
		{
			name:      "finite limit",
			mountRoot: "/",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "4:cpu,memory:/slice/app\n")
				writeFile(t, filepath.Join(root, "slice", "app", "memory.limit_in_bytes"), "134217728\n")
				writeFile(t, filepath.Join(root, "slice", "app", "memory.usage_in_bytes"), "33554432\n")
			},
			wantAvail: 100663296,
			wantOK:    true,
		},
		{
			name:      "unlimited sentinel ignored",
			mountRoot: "/",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "4:memory:/app\n")
				writeFile(t, filepath.Join(root, "app", "memory.limit_in_bytes"), "9223372036854771712\n")
				writeFile(t, filepath.Join(root, "app", "memory.usage_in_bytes"), "33554432\n")
			},
			wantOK: false,
		},
		{
			name:      "container root mount fallback",
			mountRoot: "/",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "4:memory:/host/ns/path\n")
				writeFile(t, filepath.Join(root, "memory.limit_in_bytes"), "67108864\n")
				writeFile(t, filepath.Join(root, "memory.usage_in_bytes"), "38000000\n")
			},
			wantAvail: 29108864,
			wantOK:    true,
		},
		{
			name:      "usage greater than limit saturates to zero",
			mountRoot: "/",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "4:memory:/app\n")
				writeFile(t, filepath.Join(root, "app", "memory.limit_in_bytes"), "67108864\n")
				writeFile(t, filepath.Join(root, "app", "memory.usage_in_bytes"), "70000000\n")
			},
			wantAvail: 0,
			wantOK:    true,
		},
		{
			name:      "hierarchical_memory_limit used when limit_in_bytes unlimited",
			mountRoot: "/",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "4:memory:/app\n")
				writeFile(t, filepath.Join(root, "app", "memory.limit_in_bytes"), "9223372036854771712\n")
				writeFile(t, filepath.Join(root, "app", "memory.usage_in_bytes"), "60000000\n")
				writeFile(t, filepath.Join(root, "app", "memory.stat"), "hierarchical_memory_limit 200000000\n")
			},
			wantAvail: 140000000,
			wantOK:    true,
		},
		{
			name:      "total_inactive_file preferred over inactive_file",
			mountRoot: "/",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "4:memory:/app\n")
				writeFile(t, filepath.Join(root, "app", "memory.limit_in_bytes"), "268435456\n")
				writeFile(t, filepath.Join(root, "app", "memory.usage_in_bytes"), "180000000\n")
				writeFile(t, filepath.Join(root, "app", "memory.stat"), "inactive_file 20000000\ntotal_inactive_file 100000000\n")
			},
			wantAvail: 188435456,
			wantOK:    true,
		},
		{
			name:      "inactive_file fallback when total_inactive_file absent",
			mountRoot: "/",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "4:memory:/app\n")
				writeFile(t, filepath.Join(root, "app", "memory.limit_in_bytes"), "268435456\n")
				writeFile(t, filepath.Join(root, "app", "memory.usage_in_bytes"), "180000000\n")
				writeFile(t, filepath.Join(root, "app", "memory.stat"), "inactive_file 80000000\n")
			},
			wantAvail: 168435456,
			wantOK:    true,
		},
		{
			name:      "docker cgroupns host bind-mounted root",
			mountRoot: "/docker/abc",
			setup: func(root, procFile string) {
				writeFile(t, procFile, "4:memory:/docker/abc\n")
				writeFile(t, filepath.Join(root, "memory.limit_in_bytes"), "134217728\n")
				writeFile(t, filepath.Join(root, "memory.usage_in_bytes"), "34217728\n")
			},
			wantAvail: 100000000,
			wantOK:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			root := filepath.Join(tmp, "memory")
			procFile := filepath.Join(tmp, "proc_self_cgroup")
			tc.setup(root, procFile)

			got, ok := readCgroupV1Available(root, tc.mountRoot, procFile)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (got=%d)", ok, tc.wantOK, got)
			}
			if ok && got != tc.wantAvail {
				t.Fatalf("avail = %d, want %d", got, tc.wantAvail)
			}
		})
	}
}

func TestReadProcMemInfoAvailable(t *testing.T) {
	tests := []struct {
		name      string
		content   string
		missing   bool
		wantAvail uint64
		wantOK    bool
	}{
		{
			name:      "prefers MemAvailable",
			content:   "MemTotal:       16384000 kB\nMemFree:         1024 kB\nMemAvailable:    2048 kB\n",
			wantAvail: 2048 * 1024,
			wantOK:    true,
		},
		{
			name:      "falls back to MemFree",
			content:   "MemTotal:       16384000 kB\nMemFree:         4096 kB\n",
			wantAvail: 4096 * 1024,
			wantOK:    true,
		},
		{
			name:    "malformed content",
			content: "MemAvailable:    notanumber kB\n",
			wantOK:  false,
		},
		{
			name:    "missing file",
			missing: true,
			wantOK:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "meminfo")
			if !tc.missing {
				writeFile(t, path, tc.content)
			}
			got, ok := readProcMemInfoAvailable(path)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (got=%d)", ok, tc.wantOK, got)
			}
			if ok && got != tc.wantAvail {
				t.Fatalf("avail = %d, want %d", got, tc.wantAvail)
			}
		})
	}
}

func TestConcurrencyLimitBounds(t *testing.T) {
	got := ConcurrencyLimit()
	if got < minScryptConcurrency || got > maxScryptConcurrency {
		t.Fatalf("ConcurrencyLimit() = %d, want in [%d, %d]", got, minScryptConcurrency, maxScryptConcurrency)
	}
}

func BenchmarkScryptLimiterAcquireRelease(b *testing.B) {
	lim := newScryptLimiter(func() (uint64, bool) {
		return 512 << 20, true
	}, time.Now, time.Second)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		release := lim.acquire()
		release()
	}
}
