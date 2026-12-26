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
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	minScryptConcurrency = 1
	maxScryptConcurrency = 6

	// scryptMemReserveBytes leaves headroom for Go runtime, GC, and HTTP buffers.
	scryptMemReserveBytes uint64 = 32 << 20

	// scryptMemPerOpBytes budgets 32 MiB ROMix table plus 8 MiB cushion per op.
	scryptMemPerOpBytes uint64 = 40 << 20

	limiterRefreshInterval = 2 * time.Second

	// cgroupV1UnlimitedThreshold ignores near-max sentinel limits (1 PiB).
	cgroupV1UnlimitedThreshold uint64 = 1 << 50
)

var defaultLimiter = newScryptLimiter(availableMemoryBytes, time.Now, limiterRefreshInterval)

// ConcurrencyLimit returns the current dynamic scrypt concurrency limit
// derived from available memory, always clamped to [1, 6].
func ConcurrencyLimit() int {
	return defaultLimiter.currentLimit()
}

// concurrencyForMemory computes how many concurrent scrypt operations fit in
// availBytes after reserving headroom, clamped to [1, 6].
func concurrencyForMemory(availBytes uint64) int {
	if availBytes <= scryptMemReserveBytes {
		return minScryptConcurrency
	}
	slots := (availBytes - scryptMemReserveBytes) / scryptMemPerOpBytes
	if slots >= uint64(maxScryptConcurrency) {
		return maxScryptConcurrency
	}
	n := int(slots)
	if n < minScryptConcurrency {
		return minScryptConcurrency
	}
	return n
}

type scryptLimiter struct {
	// mu protects active, limit, and lastSample.
	mu sync.Mutex

	// cond wakes waiters when an op finishes or the limit increases.
	cond *sync.Cond

	// active is the number of currently executing scrypt operations.
	active int

	// limit is the current max allowed concurrent scrypt operations.
	limit int

	// lastSample records when availMem was last probed.
	lastSample time.Time

	// refreshInterval throttles memory probes under sustained load.
	refreshInterval time.Duration

	// availMem returns available memory in bytes and whether sampling succeeded.
	availMem func() (uint64, bool)

	// now returns the current wall clock time (injectable for tests).
	now func() time.Time
}

func newScryptLimiter(
	availMem func() (uint64, bool),
	now func() time.Time,
	refreshInterval time.Duration,
) *scryptLimiter {
	if now == nil {
		now = time.Now
	}
	if refreshInterval <= 0 {
		refreshInterval = limiterRefreshInterval
	}
	l := &scryptLimiter{
		limit:           minScryptConcurrency,
		refreshInterval: refreshInterval,
		availMem:        availMem,
		now:             now,
	}
	l.cond = sync.NewCond(&l.mu)
	return l
}

func (l *scryptLimiter) currentLimit() int {
	if l.availMem == nil {
		return minScryptConcurrency
	}
	avail, ok := l.availMem()
	if !ok {
		return minScryptConcurrency
	}
	return concurrencyForMemory(avail)
}

func (l *scryptLimiter) refreshIdleLocked(now time.Time) {
	l.lastSample = now
	l.limit = l.currentLimit()
}

func (l *scryptLimiter) refreshActiveLocked(now time.Time) {
	l.lastSample = now
	prevLimit := l.limit
	avail, ok := l.availMem()
	if !ok || avail < scryptMemReserveBytes+scryptMemPerOpBytes {
		l.limit = max(minScryptConcurrency, min(l.limit, l.active))
		return
	}
	extra := (avail - scryptMemReserveBytes) / scryptMemPerOpBytes
	if extra > uint64(maxScryptConcurrency) {
		extra = uint64(maxScryptConcurrency)
	}
	l.limit = min(maxScryptConcurrency, max(minScryptConcurrency, l.active+int(extra)))
	if l.limit > prevLimit {
		l.cond.Broadcast()
	}
}

// acquire blocks until a concurrency slot is available and returns an
// idempotent release callback.
func (l *scryptLimiter) acquire() func() {
	l.mu.Lock()
	for {
		if l.active == 0 {
			l.refreshIdleLocked(l.now())
			break
		}
		now := l.now()
		if l.lastSample.IsZero() || now.Sub(l.lastSample) >= l.refreshInterval {
			l.refreshActiveLocked(now)
		}
		if l.active < l.limit {
			break
		}
		l.cond.Wait()
	}
	l.active++
	l.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			l.active--
			l.cond.Broadcast()
			l.mu.Unlock()
		})
	}
}

// availableMemoryBytes returns the minimum valid available memory reported by
// cgroup v2, cgroup v1, /proc/meminfo, and Go's GOMEMLIMIT.
func availableMemoryBytes() (uint64, bool) {
	var (
		best uint64
		ok   bool
	)
	update := func(val uint64, valid bool) {
		if !valid {
			return
		}
		if !ok || val < best {
			best = val
			ok = true
		}
	}

	v2Mount, v1Mount := parseMountInfoCgroup("/proc/self/mountinfo")

	v2Root, v2MountRoot := "/sys/fs/cgroup", "/"
	if v2Mount != nil {
		v2Root, v2MountRoot = v2Mount.mountPoint, v2Mount.mountRoot
	}
	v, valid := readCgroupV2Available(v2Root, v2MountRoot, "/proc/self/cgroup")
	update(v, valid)

	v1Root, v1MountRoot := "/sys/fs/cgroup/memory", "/"
	if v1Mount != nil {
		v1Root, v1MountRoot = v1Mount.mountPoint, v1Mount.mountRoot
	}
	v, valid = readCgroupV1Available(v1Root, v1MountRoot, "/proc/self/cgroup")
	update(v, valid)

	v, valid = readProcMemInfoAvailable("/proc/meminfo")
	update(v, valid)

	v, valid = readGoMemLimitAvailable()
	update(v, valid)

	return best, ok
}

type cgroupMount struct {
	// mountPoint is where the cgroup filesystem is mounted in this namespace.
	mountPoint string

	// mountRoot is the host cgroup path corresponding to mountPoint.
	mountRoot string
}

type memoryStat struct {
	// inactiveFile is the reclaimable file-backed page cache from memory.stat.
	inactiveFile uint64

	// totalInactiveFile is the hierarchical reclaimable file cache on cgroup v1.
	totalInactiveFile uint64

	// hasTotalInactive reports whether total_inactive_file was present.
	hasTotalInactive bool

	// hierarchicalLimit is the cgroup v1 hierarchical_memory_limit value.
	hierarchicalLimit uint64

	// hasHierarchical reports whether hierarchical_memory_limit was present.
	hasHierarchical bool
}

func parseMountInfoCgroup(mountInfoPath string) (v2 *cgroupMount, v1Mem *cgroupMount) {
	data, err := os.ReadFile(mountInfoPath)
	if err != nil {
		return nil, nil
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		sep := -1
		for i, f := range fields {
			if f == "-" {
				sep = i
				break
			}
		}
		if sep < 5 || sep+3 >= len(fields) {
			continue
		}
		mountRoot := fields[3]
		mountPoint := fields[4]
		fsType := fields[sep+1]
		superOpts := fields[sep+3]

		if v2 == nil && fsType == "cgroup2" {
			v2 = &cgroupMount{
				mountPoint: mountPoint,
				mountRoot:  mountRoot,
			}
			continue
		}
		if v1Mem == nil && fsType == "cgroup" {
			for _, opt := range strings.Split(superOpts, ",") {
				if opt == "memory" {
					v1Mem = &cgroupMount{
						mountPoint: mountPoint,
						mountRoot:  mountRoot,
					}
					break
				}
			}
		}
		if v2 != nil && v1Mem != nil {
			break
		}
	}
	return v2, v1Mem
}

func stripCgroupMountRoot(cgroupRel, mountRoot string) string {
	rel := filepath.Clean("/" + cgroupRel)
	mroot := filepath.Clean("/" + mountRoot)
	if mroot == "/" {
		return strings.TrimPrefix(rel, "/")
	}
	if rel == mroot {
		return ""
	}
	if strings.HasPrefix(rel, mroot+"/") {
		return strings.TrimPrefix(rel, mroot+"/")
	}
	// Under cgroupns=private, proc/self/cgroup is namespace-relative (e.g. "/")
	// while mountRoot may still reflect the host path (e.g. "/docker/<id>").
	return strings.TrimPrefix(rel, "/")
}

func readMemoryStatValues(path string) memoryStat {
	data, err := os.ReadFile(path)
	if err != nil {
		return memoryStat{}
	}
	var st memoryStat
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		val, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "inactive_file":
			st.inactiveFile = val
		case "total_inactive_file":
			st.totalInactiveFile = val
			st.hasTotalInactive = true
		case "hierarchical_memory_limit":
			st.hierarchicalLimit = val
			st.hasHierarchical = true
		}
	}
	return st
}

func readUintFile(path string, parse func(raw string) (uint64, bool)) (uint64, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	return parse(strings.TrimSpace(string(raw)))
}

func readCgroupV2Available(cgroupRoot, mountRoot, procSelfCgroup string) (uint64, bool) {
	rel := stripCgroupMountRoot(parseCgroupV2Path(procSelfCgroup), mountRoot)
	parseV2Limit := func(raw string) (uint64, bool) {
		if raw == "max" {
			return 0, false
		}
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || v == 0 {
			return 0, false
		}
		return v, true
	}
	parseUsage := func(raw string) (uint64, bool) {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return 0, false
		}
		return v, true
	}

	return walkCgroupAvailable(cgroupRoot, rel, func(dir string) (uint64, bool) {
		var (
			limit    uint64
			hasLimit bool
		)
		for _, name := range []string{"memory.max", "memory.high"} {
			if v, ok := readUintFile(filepath.Join(dir, name), parseV2Limit); ok {
				if !hasLimit || v < limit {
					limit = v
					hasLimit = true
				}
			}
		}
		if !hasLimit {
			return 0, false
		}
		current, ok := readUintFile(filepath.Join(dir, "memory.current"), parseUsage)
		if !ok {
			return 0, false
		}
		st := readMemoryStatValues(filepath.Join(dir, "memory.stat"))
		workingSet := saturatingSub(current, st.inactiveFile)
		return saturatingSub(limit, workingSet), true
	})
}

func readCgroupV1Available(cgroupMemRoot, mountRoot, procSelfCgroup string) (uint64, bool) {
	rel := stripCgroupMountRoot(parseCgroupV1MemoryPath(procSelfCgroup), mountRoot)
	parseV1Limit := func(raw string) (uint64, bool) {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || v == 0 || v >= cgroupV1UnlimitedThreshold {
			return 0, false
		}
		return v, true
	}
	parseUsage := func(raw string) (uint64, bool) {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return 0, false
		}
		return v, true
	}

	return walkCgroupAvailable(cgroupMemRoot, rel, func(dir string) (uint64, bool) {
		st := readMemoryStatValues(filepath.Join(dir, "memory.stat"))
		var (
			limit    uint64
			hasLimit bool
		)
		if v, ok := readUintFile(filepath.Join(dir, "memory.limit_in_bytes"), parseV1Limit); ok {
			limit = v
			hasLimit = true
		}
		if st.hasHierarchical && st.hierarchicalLimit > 0 && st.hierarchicalLimit < cgroupV1UnlimitedThreshold {
			if !hasLimit || st.hierarchicalLimit < limit {
				limit = st.hierarchicalLimit
				hasLimit = true
			}
		}
		if !hasLimit {
			return 0, false
		}
		usage, ok := readUintFile(filepath.Join(dir, "memory.usage_in_bytes"), parseUsage)
		if !ok {
			return 0, false
		}
		reclaimable := st.inactiveFile
		if st.hasTotalInactive {
			reclaimable = st.totalInactiveFile
		}
		workingSet := saturatingSub(usage, reclaimable)
		return saturatingSub(limit, workingSet), true
	})
}

func walkCgroupAvailable(
	root string,
	rel string,
	dirAvail func(dir string) (uint64, bool),
) (uint64, bool) {
	cleanRoot := filepath.Clean(root)
	cur := cleanRoot
	if rel != "" {
		cleanRel := strings.TrimPrefix(filepath.Clean("/"+rel), "/")
		if cleanRel != "" && cleanRel != "." {
			cur = filepath.Join(cleanRoot, cleanRel)
		}
	}

	var (
		best uint64
		ok   bool
	)
	for {
		if avail, valid := dirAvail(cur); valid {
			if !ok || avail < best {
				best = avail
				ok = true
			}
		}

		if cur == cleanRoot {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		// Ensure ancestor traversal never escapes cleanRoot.
		if cleanRoot != "/" && parent != cleanRoot && !strings.HasPrefix(parent, cleanRoot+string(filepath.Separator)) {
			cur = cleanRoot
			continue
		}
		cur = parent
	}
	return best, ok
}

func parseCgroupV2Path(procSelfCgroup string) string {
	data, err := os.ReadFile(procSelfCgroup)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if after, ok := strings.CutPrefix(strings.TrimSpace(line), "0::"); ok {
			return strings.TrimSpace(after)
		}
	}
	return ""
}

func parseCgroupV1MemoryPath(procSelfCgroup string) string {
	data, err := os.ReadFile(procSelfCgroup)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		for _, ctrl := range strings.Split(parts[1], ",") {
			if ctrl == "memory" {
				return strings.TrimSpace(parts[2])
			}
		}
	}
	return ""
}

func readProcMemInfoAvailable(path string) (uint64, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	var (
		memFree uint64
		hasFree bool
	)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			if val, ok := parseMemInfoKB(after); ok {
				return val, true
			}
		} else if after, ok := strings.CutPrefix(line, "MemFree:"); ok {
			if val, ok := parseMemInfoKB(after); ok {
				memFree = val
				hasFree = true
			}
		}
	}
	if hasFree {
		return memFree, true
	}
	return 0, false
}

func parseMemInfoKB(raw string) (uint64, bool) {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return 0, false
	}
	kb, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil {
		return 0, false
	}
	if kb > math.MaxUint64/1024 {
		return math.MaxUint64, true
	}
	return kb * 1024, true
}

func readGoMemLimitAvailable() (uint64, bool) {
	limit := debug.SetMemoryLimit(-1)
	if limit <= 0 || limit == math.MaxInt64 {
		return 0, false
	}

	samples := []metrics.Sample{
		{Name: "/memory/classes/total:bytes"},
		{Name: "/memory/classes/heap/released:bytes"},
	}
	metrics.Read(samples)

	if samples[0].Value.Kind() != metrics.KindUint64 ||
		samples[1].Value.Kind() != metrics.KindUint64 {
		return 0, false
	}

	total := samples[0].Value.Uint64()
	released := samples[1].Value.Uint64()
	used := saturatingSub(total, released)
	return saturatingSub(uint64(limit), used), true
}

func saturatingSub(a, b uint64) uint64 {
	if a <= b {
		return 0
	}
	return a - b
}
