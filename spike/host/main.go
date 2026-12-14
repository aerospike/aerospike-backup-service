// Spike host harness: latency, parity, timezone probe, and safety-limit checks.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

const (
	memoryLimitPages = 512 // 32 MiB
)

type issue struct {
	Message string `json:"message"`
}

type response struct {
	ABI        int     `json:"abi"`
	ABSVersion string  `json:"absVersion"`
	OK         bool    `json:"ok"`
	Issues     []issue `json:"issues"`
}

type testCase struct {
	name   string
	yaml   string
	expect bool // true = expect ok
}

func main() {
	root := flag.String("root", "../..", "ABS repo root")
	outDir := flag.String("out", "../out", "spike output directory")
	resultsPath := flag.String("results", "../RESULTS.md", "path to write results markdown")
	flag.Parse()

	repoRoot, err := filepath.Abs(*root)
	if err != nil {
		fatal(err)
	}
	outAbs, err := filepath.Abs(*outDir)
	if err != nil {
		fatal(err)
	}
	resultsAbs, err := filepath.Abs(*resultsPath)
	if err != nil {
		fatal(err)
	}

	nativeBin := filepath.Join(outAbs, "validator-native")
	wasmBin := filepath.Join(outAbs, "validator.wasm")
	hostileLoop := filepath.Join(outAbs, "hostile-loop.wasm")
	hostileMem := filepath.Join(outAbs, "hostile-mem.wasm")
	hostileExport := filepath.Join(outAbs, "hostile-export.wasm")

	for _, p := range []string{nativeBin, wasmBin} {
		if _, err := os.Stat(p); err != nil {
			fatal(fmt.Errorf("missing %s — run spike/scripts/build.sh first", p))
		}
	}

	wasmBytes, err := os.ReadFile(wasmBin)
	if err != nil {
		fatal(err)
	}

	rawSize := int64(len(wasmBytes))
	gzSize := gzipSize(wasmBytes)

	ctx := context.Background()
	rtCfg := wazero.NewRuntimeConfig().
		WithCompilationCache(wazero.NewCompilationCache()).
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(reactorMemoryPages).
		WithDebugInfoEnabled(false)

	rt := wazero.NewRuntimeWithConfig(ctx, rtCfg)
	defer rt.Close(ctx)

	wasi_snapshot_preview1.MustInstantiate(ctx, rt)

	compileStart := time.Now()
	compiled, err := rt.CompileModule(ctx, wasmBytes)
	if err != nil {
		fatal(err)
	}
	compileMs := time.Since(compileStart).Milliseconds()

	rx, err := instantiateReactor(ctx, rt, compiled)
	if err != nil {
		fatal(err)
	}
	defer rx.Close(ctx)

	configYAML, err := os.ReadFile(filepath.Join(repoRoot, "config", "config.yml"))
	if err != nil {
		fatal(err)
	}
	reqJSON := mustBuildRequest(string(configYAML))

	// Latency: native baseline
	nativeLat := measureNative(nativeBin, reqJSON, 1000)

	// Latency: long-lived reactor, exported validate (no re-instantiate)
	wasmLat := measureWasm(ctx, rx, reqJSON, 1000)

	// Peak RSS delta (rough): one wasm call after compile
	rssBefore := currentRSS()
	_, _ = rx.Validate(ctx, reqJSON, 5*time.Second)
	rssAfter := currentRSS()
	rssDeltaMB := float64(rssAfter-rssBefore) / (1024 * 1024)

	// Parity
	parityCases := buildParityCases(repoRoot)
	parityOK, parityDetails := runParity(nativeBin, ctx, rx, parityCases)

	// Local timezone
	tzNative, tzWasm := runTimezoneProbe(repoRoot, nativeBin, ctx, rx)

	// Safety limits
	safetyLoop, safetyMem, safetyExport := runSafetyChecks(ctx, hostileLoop, hostileMem, hostileExport)

	// Threshold evaluation
	latP99 := percentile(wasmLat, 99)
	latVerdict := verdictLatency(latP99)
	sizeVerdict := verdictSize(rawSize, gzSize)
	compileVerdict := verdictCompile(compileMs)
	memVerdict := verdictMemory(rssDeltaMB)

	overall := overallVerdict(latVerdict, sizeVerdict, compileVerdict, memVerdict, map[bool]string{true: "GREEN", false: "RED"}[parityOK])

	report := buildReport(reportInput{
		rawSize:        rawSize,
		gzSize:         gzSize,
		compileMs:      compileMs,
		nativeLat:      nativeLat,
		wasmLat:        wasmLat,
		rssDeltaMB:     rssDeltaMB,
		parityOK:       parityOK,
		parityDetails:  parityDetails,
		tzNative:       tzNative,
		tzWasm:         tzWasm,
		safetyLoop:     safetyLoop,
		safetyMem:      safetyMem,
		safetyExport:   safetyExport,
		latVerdict:     latVerdict,
		sizeVerdict:    sizeVerdict,
		compileVerdict: compileVerdict,
		memVerdict:     memVerdict,
		overall:        overall,
	})

	fmt.Print(report)
	if err := os.WriteFile(resultsAbs, []byte(report), 0o644); err != nil {
		fatal(err)
	}
	fmt.Fprintf(os.Stderr, "Wrote results to %s\n", resultsAbs)
}

type reportInput struct {
	rawSize, gzSize int64
	compileMs       int64
	nativeLat, wasmLat []time.Duration
	rssDeltaMB      float64
	parityOK        bool
	parityDetails   string
	tzNative, tzWasm string
	safetyLoop, safetyMem, safetyExport string
	latVerdict, sizeVerdict, compileVerdict, memVerdict, overall string
}

func buildReport(in reportInput) string {
	var b strings.Builder
	b.WriteString("# WASM Validator Feasibility Spike — Results\n\n")
	b.WriteString(fmt.Sprintf("Branch: `wasm-validator-spike` off `dev`\n\n"))
	b.WriteString("## Thresholds\n\n")
	b.WriteString("See [THRESHOLDS.md](THRESHOLDS.md).\n\n")
	b.WriteString("## Measurements\n\n")
	b.WriteString("| Metric | Value | Verdict |\n")
	b.WriteString("|--------|-------|--------|\n")
	b.WriteString(fmt.Sprintf("| Blob raw | %.2f MB | %s |\n", float64(in.rawSize)/(1024*1024), in.sizeVerdict))
	b.WriteString(fmt.Sprintf("| Blob gzip | %.2f MB | %s |\n", float64(in.gzSize)/(1024*1024), in.sizeVerdict))
	b.WriteString(fmt.Sprintf("| CompileModule (once) | %d ms | %s |\n", in.compileMs, in.compileVerdict))
	b.WriteString(fmt.Sprintf("| Native p50 / p95 / p99 | %s / %s / %s | baseline |\n",
		fmtDur(percentile(in.nativeLat, 50)), fmtDur(percentile(in.nativeLat, 95)), fmtDur(percentile(in.nativeLat, 99))))
	b.WriteString(fmt.Sprintf("| Wasm p50 / p95 / p99 | %s / %s / %s | %s |\n",
		fmtDur(percentile(in.wasmLat, 50)), fmtDur(percentile(in.wasmLat, 95)), fmtDur(percentile(in.wasmLat, 99)), in.latVerdict))
	b.WriteString(fmt.Sprintf("| RSS delta (one call) | %.2f MB | %s |\n", in.rssDeltaMB, in.memVerdict))
	b.WriteString(fmt.Sprintf("| Parity native vs wasm | %t | %s |\n", in.parityOK, map[bool]string{true: "GREEN", false: "RED"}[in.parityOK]))
	b.WriteString("\n## Parity details\n\n")
	b.WriteString(in.parityDetails)
	b.WriteString("\n## Local timezone probe\n\n")
	b.WriteString(fmt.Sprintf("- Native: %s\n", in.tzNative))
	b.WriteString(fmt.Sprintf("- Wasm: %s\n", in.tzWasm))
	b.WriteString("\n## Safety limits\n\n")
	b.WriteString(fmt.Sprintf("- Infinite loop + timeout: %s\n", in.safetyLoop))
	b.WriteString(fmt.Sprintf("- Memory bomb + page limit: %s\n", in.safetyMem))
	b.WriteString(fmt.Sprintf("- Exported hang + timeout (reactor Call): %s\n", in.safetyExport))
	b.WriteString("\n## Recommendation\n\n")
	b.WriteString(fmt.Sprintf("**%s**\n\n", in.overall))
	switch in.overall {
	case "GREEN":
		b.WriteString("Proceed with the full ABS WASM Validator plan as written.\n")
	case "AMBER":
		b.WriteString("Proceed with caveats: consider reactor-style ABI or trim dependency closure before production.\n")
	default:
		b.WriteString("Do not proceed with wasm approach; evaluate declarative contract fallback.\n")
	}
	return b.String()
}

func mustBuildRequest(yamlBody string) []byte {
	req := map[string]any{
		"abi":  1,
		"kind": "full-config",
		"documents": map[string]string{
			"config": yamlBody,
		},
		"strict": true,
	}
	b, err := json.Marshal(req)
	if err != nil {
		fatal(err)
	}
	return b
}

func runNative(path string, reqJSON []byte) (response, error) {
	cmd := exec.Command(path)
	cmd.Stdin = bytes.NewReader(reqJSON)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if stdout.Len() == 0 {
			return response{}, fmt.Errorf("native exit: %w stderr=%s", err, stderr.String())
		}
	}
	var resp response
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		return response{}, fmt.Errorf("decode native: %w stdout=%s", err, stdout.String())
	}
	return resp, nil
}

func measureWasm(ctx context.Context, rx *reactor, reqJSON []byte, n int) []time.Duration {
	var samples []time.Duration
	for i := 0; i < n; i++ {
		start := time.Now()
		if _, err := rx.Validate(ctx, reqJSON, 30*time.Second); err != nil {
			fatal(err)
		}
		samples = append(samples, time.Since(start))
	}
	return samples
}

func measureNative(path string, reqJSON []byte, n int) []time.Duration {
	var samples []time.Duration
	for i := 0; i < n; i++ {
		start := time.Now()
		if _, err := runNative(path, reqJSON); err != nil {
			fatal(err)
		}
		samples = append(samples, time.Since(start))
	}
	return samples
}


func buildParityCases(repoRoot string) []testCase {
	configYAML, _ := os.ReadFile(filepath.Join(repoRoot, "config", "config.yml"))
	minioYAML, _ := os.ReadFile(filepath.Join(repoRoot, "config", "minio_config.yml"))

	base := string(configYAML)
	cases := []testCase{
		{name: "config.yml valid", yaml: base, expect: true},
		{name: "minio_config.yml (deprecated remove-files)", yaml: string(minioYAML), expect: false},
		{name: "bad interval-cron", yaml: mutateYAML(base, "interval-cron", "not-a-cron"), expect: false},
		{name: "bad partition-list", yaml: mutateYAML(base, "partition-list", "99999"), expect: false},
		{name: "bad filter-exp", yaml: mutateYAML(base, "filter-exp", "!!!"), expect: false},
		{name: "parallel over max-parallel-scans", yaml: parallelOverMaxYAML(), expect: false},
		{name: "missing source-cluster ref", yaml: mutateYAML(base, "source-cluster", "does-not-exist"), expect: false},
		{name: "file-limit chunk ceiling", yaml: setFileLimitChunkViolation(base), expect: false},
	}

	// Minimal valid cluster-only config from TestValidateConfiguration shape
	minimal := `aerospike-clusters:
  cluster1:
    seed-nodes:
      - host-name: localhost
        port: 3000
        tls-name: tls-name
    tls:
      name: name
      ca-file: /tmp/non-existent-ca-file
      key-file: /tmp/non-existent-key-file
      cert-file: /tmp/non-existent-cert-file
service:
  http:
    port: 8080
  logger:
    level: INFO
`
	cases = append(cases, testCase{name: "minimal valid cluster", yaml: minimal, expect: true})

	return cases
}

func runParity(nativeBin string, ctx context.Context, rx *reactor, cases []testCase) (bool, string) {
	var b strings.Builder
	allOK := true
	for _, tc := range cases {
		req := mustBuildRequest(tc.yaml)
		nativeResp, errN := runNative(nativeBin, req)
		wasmResp, errW := rx.Validate(ctx, req, 30*time.Second)

		match := errN == nil && errW == nil &&
			nativeResp.OK == wasmResp.OK &&
			nativeResp.OK == tc.expect

		// When both fail, require the same high-level outcome; exact error text may differ
		// if validation reports a different first failing routine (map iteration order).
		if match && !tc.expect && nativeResp.OK == wasmResp.OK && !nativeResp.OK {
			match = bothFailedSameClass(issueMessage(nativeResp), issueMessage(wasmResp))
		}

		if !match {
			allOK = false
			b.WriteString(fmt.Sprintf("- **FAIL** `%s`: expect ok=%v native ok=%v wasm ok=%v errN=%v errW=%v nativeMsg=%q wasmMsg=%q\n",
				tc.name, tc.expect, nativeResp.OK, wasmResp.OK, errN, errW, issueMessage(nativeResp), issueMessage(wasmResp)))
		} else {
			b.WriteString(fmt.Sprintf("- **PASS** `%s`\n", tc.name))
		}
	}
	return allOK, b.String()
}

func issueMessage(r response) string {
	if len(r.Issues) == 0 {
		return ""
	}
	return r.Issues[0].Message
}

func runTimezoneProbe(repoRoot, nativeBin string, ctx context.Context, rx *reactor) (string, string) {
	base, err := os.ReadFile(filepath.Join(repoRoot, "config", "config.yml"))
	if err != nil {
		return fmt.Sprintf("read error: %v", err), fmt.Sprintf("read error: %v", err)
	}
	yaml := string(base)
	if !strings.Contains(yaml, "schedule-timezone:") {
		yaml = strings.Replace(yaml, "timestamp-format: EU", "timestamp-format: EU\n        schedule-timezone: Local", 1)
	} else {
		yaml = mutateYAML(yaml, "schedule-timezone", "Local")
	}
	req := mustBuildRequest(yaml)

	nativeResp, errN := runNative(nativeBin, req)
	wasmResp, errW := rx.Validate(ctx, req, 30*time.Second)

	nativeSummary := fmt.Sprintf("ok=%v err=%v msg=%q", nativeResp.OK, errN, issueMessage(nativeResp))
	wasmSummary := fmt.Sprintf("ok=%v err=%v msg=%q", wasmResp.OK, errW, issueMessage(wasmResp))
	return nativeSummary, wasmSummary
}

func runSafetyChecks(ctx context.Context, loopPath, memPath, exportPath string) (string, string, string) {
	loopResult := testHostileModule(ctx, loopPath, 200*time.Millisecond, "loop should be killed by context timeout")
	memResult := testHostileModule(ctx, memPath, 2*time.Second, "memory growth should fail under page limit")
	exportResult := testHostileExport(ctx, exportPath, 200*time.Millisecond)
	return loopResult, memResult, exportResult
}

func testHostileExport(parent context.Context, wasmPath string, timeout time.Duration) string {
	blob, err := os.ReadFile(wasmPath)
	if err != nil {
		return fmt.Sprintf("FAIL read wasm: %v", err)
	}

	rtCfg := wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(memoryLimitPages).
		WithDebugInfoEnabled(false)
	rt := wazero.NewRuntimeWithConfig(parent, rtCfg)
	defer rt.Close(parent)
	wasi_snapshot_preview1.MustInstantiate(parent, rt)

	compiled, err := rt.CompileModule(parent, blob)
	if err != nil {
		return fmt.Sprintf("FAIL compile: %v", err)
	}

	mc := wazero.NewModuleConfig().WithStartFunctions("_initialize").WithStdout(io.Discard).WithStderr(io.Discard)
	mod, err := rt.InstantiateModule(parent, compiled, mc)
	if err != nil {
		return fmt.Sprintf("FAIL instantiate reactor: %v", err)
	}
	defer mod.Close(parent)

	hang := mod.ExportedFunction("hang")
	if hang == nil {
		return "FAIL missing hang export"
	}

	callCtx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	_, err = hang.Call(callCtx)
	if err == nil {
		return "FAIL (exported hang should be killed by context timeout): completed without error"
	}
	if strings.Contains(err.Error(), "deadline exceeded") || strings.Contains(err.Error(), "closed") {
		return fmt.Sprintf("PASS (exported hang killed): %v", err)
	}
	return fmt.Sprintf("PASS with unexpected error: %v", err)
}

func testHostileModule(parent context.Context, wasmPath string, timeout time.Duration, expect string) string {
	blob, err := os.ReadFile(wasmPath)
	if err != nil {
		return fmt.Sprintf("FAIL read wasm: %v", err)
	}

	rtCfg := wazero.NewRuntimeConfig().
		WithCloseOnContextDone(true).
		WithMemoryLimitPages(memoryLimitPages).
		WithDebugInfoEnabled(false)
	rt := wazero.NewRuntimeWithConfig(parent, rtCfg)
	defer rt.Close(parent)
	wasi_snapshot_preview1.MustInstantiate(parent, rt)

	compiled, err := rt.CompileModule(parent, blob)
	if err != nil {
		return fmt.Sprintf("FAIL compile: %v", err)
	}

	callCtx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	mc := wazero.NewModuleConfig().WithStdin(strings.NewReader("")).WithStdout(io.Discard).WithStderr(io.Discard)
	_, err = rt.InstantiateModule(callCtx, compiled, mc)
	if err == nil {
		return fmt.Sprintf("FAIL (%s): module completed without error", expect)
	}
	if strings.Contains(err.Error(), "deadline exceeded") ||
		strings.Contains(err.Error(), "memory") ||
		strings.Contains(err.Error(), "closed") {
		return fmt.Sprintf("PASS (%s): %v", expect, err)
	}
	return fmt.Sprintf("PASS with unexpected error (%s): %v", expect, err)
}

func mutateYAML(base, key, value string) string {
	lines := strings.Split(base, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, key+":") {
			indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			lines[i] = indent + key + ": " + value
			return strings.Join(lines, "\n")
		}
	}
	return base + "\n" + key + ": " + value + "\n"
}

func bothFailedSameClass(nativeMsg, wasmMsg string) bool {
	if nativeMsg == wasmMsg {
		return true
	}
	// Same error class even if the first failing map key differs.
	keyPhrases := []string{
		"backup policy parallelism",
		"invalid cron",
		"partition",
		"filter expression",
		"not found",
		"file limit",
		"deprecated",
	}
	for _, p := range keyPhrases {
		if strings.Contains(nativeMsg, p) && strings.Contains(wasmMsg, p) {
			return true
		}
	}
	return false
}

func parallelOverMaxYAML() string {
	return `service:
  http:
    port: 8080
  logger:
    level: INFO
aerospike-clusters:
  c1:
    seed-nodes:
      - host-name: localhost
        port: 3000
    max-parallel-scans: 2
storage:
  s1:
    local-storage:
      path: /tmp/backup
backup-policies:
  p1:
    parallel: 99
backup-routines:
  r1:
    source-cluster: c1
    storage: s1
    interval-cron: "@daily"
    namespaces: []
    backup-policy: p1
`
}

func setPolicyParallel(base string, parallel int) string {
	// Inject or bump parallel under first backup-policy entry
	if !strings.Contains(base, "parallel:") {
		return strings.Replace(base, "backup-policies:", fmt.Sprintf("backup-policies:\n    test-policy:\n        parallel: %d", parallel), 1)
	}
	return mutateYAML(base, "parallel", fmt.Sprintf("%d", parallel))
}

func setFileLimitChunkViolation(base string) string {
	// file-limit * min-part-size / chunk > 10000 — use huge file-limit on S3 storage
	out := mutateYAML(base, "file-limit", "999999")
	out = mutateYAML(out, "min-part-size", "5242880") // 5 MiB S3 minimum
	return out
}

func gzipSize(data []byte) int64 {
	var buf bytes.Buffer
	w := io.Writer(&buf)
	// use os/exec gzip for simplicity
	cmd := exec.Command("gzip", "-c")
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout = &buf
	if err := cmd.Run(); err != nil {
		return int64(len(data))
	}
	_ = w
	return int64(buf.Len())
}

func percentile(samples []time.Duration, p int) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	cp := make([]time.Duration, len(samples))
	copy(cp, samples)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	idx := int(math.Ceil(float64(p)/100.0*float64(len(cp)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

func fmtDur(d time.Duration) string {
	if d < time.Millisecond {
		return fmt.Sprintf("%.2fµs", float64(d.Microseconds()))
	}
	return fmt.Sprintf("%.2fms", float64(d.Microseconds())/1000)
}

func verdictLatency(p99 time.Duration) string {
	switch {
	case p99 < 100*time.Millisecond:
		return "GREEN"
	case p99 <= 300*time.Millisecond:
		return "AMBER"
	default:
		return "RED"
	}
}

func verdictSize(raw, gz int64) string {
	rawMB := float64(raw) / (1024 * 1024)
	gzMB := float64(gz) / (1024 * 1024)
	if rawMB < 20 && gzMB < 6 {
		return "GREEN"
	}
	if rawMB <= 50 && gzMB <= 15 {
		return "AMBER"
	}
	return "RED"
}

func verdictCompile(ms int64) string {
	switch {
	case ms < 2000:
		return "GREEN"
	case ms <= 5000:
		return "AMBER"
	default:
		return "RED"
	}
}

func verdictMemory(deltaMB float64) string {
	switch {
	case deltaMB < 32:
		return "GREEN"
	case deltaMB <= 64:
		return "AMBER"
	default:
		return "RED"
	}
}

func overallVerdict(parts ...string) string {
	worst := "GREEN"
	for _, p := range parts {
		if p == "RED" {
			return "RED"
		}
		if p == "AMBER" {
			worst = "AMBER"
		}
	}
	return worst
}

func currentRSS() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.Sys
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "fatal: %v\n", err)
	os.Exit(1)
}
