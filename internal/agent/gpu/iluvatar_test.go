package gpu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
)

func readIluvatarFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// Recorded on this host on 2026-12-07 (ixsmi 5.0.0): sixteen MR-V100 cards.
func TestParseIluvatarInfoReadsTheRecordedInventory(t *testing.T) {
	gpus, err := parseIluvatarInfo(readIluvatarFixture(t, "iluvatar-query-gpu-info.csv"))
	if err != nil || len(gpus) != 16 {
		t.Fatalf("parseIluvatarInfo() = %d cards, %v; want 16", len(gpus), err)
	}
	first := gpus[0]
	if first.Index != 0 || first.UUID != "GPU-6dafae55-b361-5d63-8c98-5a9eab85580b" || first.PCIeBDF != "0000:1b:00.0" {
		t.Fatalf("card 0 identity = %+v", first)
	}
	if first.Name != "MR-V100" || first.ArchID != "MR-V100" || first.Vendor != accelerator.VendorIluvatar {
		t.Fatalf("card 0 name = %q, arch = %q, vendor = %q", first.Name, first.ArchID, first.Vendor)
	}
	if first.MemoryTotalBytes != 32768*1024*1024 || first.PowerLimitWatts != 150 || first.DriverVersion != "5.0.0" {
		t.Fatalf("card 0 facts = %+v", first)
	}
	if !first.Healthy || first.HealthStatus != accelerator.HealthOK {
		t.Fatalf("a card with no errors = %+v", first)
	}
}

func TestParseIluvatarInfoRefusesAnIncompleteListing(t *testing.T) {
	good := readIluvatarFixture(t, "iluvatar-query-gpu-info.csv")
	lines := strings.Split(strings.TrimRight(good, "\n"), "\n")
	cases := map[string]string{
		"a truncated row":        strings.Join(lines[:1], "\n") + "\n1, Iluvatar MR-V100\n",
		"a repeated index":       strings.Join([]string{lines[0], strings.Replace(lines[1], "\n", "", 1)}, "\n") + "\n" + strings.Replace(lines[1], "1,", "0,", 1),
		"a repeated PCI address": lines[0] + "\n" + strings.Replace(lines[1], "00000000:1C:00.0", "00000000:1B:00.0", 1),
		"a non-numeric index":    strings.Replace(lines[0], "0, Iluvatar", "x, Iluvatar", 1),
	}
	for name, out := range cases {
		if gpus, err := parseIluvatarInfo(out); err == nil {
			t.Errorf("%s: parsed %d cards, want a refused listing", name, len(gpus))
		}
	}
}

func TestParseIluvatarInfoFlagsUncorrectedMemoryErrors(t *testing.T) {
	row := "3, Iluvatar MR-V100, GPU-12b46904-de51-5d6c-83ac-7de06e5c2e1b, 00000000:20:00.0, 32768, 150, 5.0.0, 2, 0"
	gpus, err := parseIluvatarInfo(row)
	if err != nil || len(gpus) != 1 {
		t.Fatalf("parseIluvatarInfo() = %+v, %v", gpus, err)
	}
	if gpus[0].HealthCode != accelerator.HealthMemoryUncorrectable || gpus[0].Healthy {
		t.Fatalf("a card with volatile uncorrected errors = %+v", gpus[0])
	}
	history := strings.Replace(row, ", 2, 0", ", 0, 4", 1)
	gpus, err = parseIluvatarInfo(history)
	if err != nil || len(gpus) != 1 {
		t.Fatalf("parseIluvatarInfo(history) = %+v, %v", gpus, err)
	}
	if gpus[0].HealthCode != accelerator.HealthMemoryErrorHistory || !gpus[0].Healthy {
		t.Fatalf("a card with lifetime errors only = %+v", gpus[0])
	}
}

func TestParseIluvatarMetricsReadsMemoryInBytes(t *testing.T) {
	metrics, err := parseIluvatarMetrics(readIluvatarFixture(t, "iluvatar-query-gpu-metrics.csv"))
	if err != nil || len(metrics) != 16 {
		t.Fatalf("parseIluvatarMetrics() = %d rows, %v; want 16", len(metrics), err)
	}
	m := metrics[0]
	if m.Index != 0 || m.Vendor != accelerator.VendorIluvatar {
		t.Fatalf("metric 0 = %+v", m)
	}
	if m.Values["gpuworks_gpu_memory_total_bytes"] != 32768*1024*1024 {
		t.Fatalf("total memory = %v", m.Values["gpuworks_gpu_memory_total_bytes"])
	}
	if m.Values["gpuworks_gpu_memory_used_bytes"] != 30826*1024*1024 {
		t.Fatalf("used memory = %v", m.Values["gpuworks_gpu_memory_used_bytes"])
	}
}

// Probe runs ixsmi through the PATH it finds it on: the same path the
// agent uses on a host, so this exercises the real listing and the baseline.
func TestIluvatarProbePublishesTheIdentitiesAGrantIsCheckedAgainst(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in\n--query-gpu=index,name,uuid*) /bin/cat " + filepath.Join(wd(t), "testdata", "iluvatar-query-gpu-info.csv") + " ;;\n*) exit 2 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(bin, "ixsmi"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)

	p := &IluvatarProber{hostRoot: t.TempDir()}
	gpus, err := p.Probe(context.Background())
	if err != nil || len(gpus) != 16 || gpus[1].UUID != "GPU-e3ae6845-d569-5ee2-9c14-fe839a169248" {
		t.Fatalf("Probe() = %d cards, %v", len(gpus), err)
	}
	if got := p.seen.all(); len(got) != 16 {
		t.Fatalf("baseline holds %d cards, want 16", len(got))
	}
}

// No runtime is declared for these cards, so nothing is granted to a
// workload, whatever index it asks for.
func TestIluvatarRefusesEveryWorkloadGrant(t *testing.T) {
	p := &IluvatarProber{}
	if inj := p.RuntimeInjection([]int{0}); inj.UnsupportedReason == "" {
		t.Fatalf("RuntimeInjection granted a device: %+v", inj)
	}
	if inj := p.RuntimeInjection(nil); inj.UnsupportedReason != "" || len(inj.Grant.Devices) != 0 {
		t.Fatalf("RuntimeInjection(nil) = %+v, want an empty grant", inj)
	}
}

func wd(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}
