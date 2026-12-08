package gpu

import (
	"context"
	"encoding/csv"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
)

// IluvatarProber reads Iluvatar Corex cards (MR-V100) through ixsmi. The
// cards are found and monitored only: no runtime is declared for them
// (accelerator.iluvatarVendor), so RuntimeInjection refuses every request.
type IluvatarProber struct {
	// seen is what each card was when ixsmi last listed it.
	seen cardBaseline

	// hostRoot is where the host's /sys is read for the PCI roster; empty
	// means "/". A test sets it so the roster describes its fixture
	// rather than whatever is in the machine running the test.
	hostRoot string
}

func (p *IluvatarProber) Vendor() string { return accelerator.VendorIluvatar }

func (p *IluvatarProber) Available() bool {
	if _, err := lookCLI("ixsmi"); err != nil {
		return false
	}
	_, err := queryIluvatar(context.Background(), "--query-gpu=index", "--format=csv,noheader,nounits")
	return err == nil
}

const iluvatarInfoFields = "index,name,uuid,pci.bus_id,memory.total,gpu.current.power.limit,driver_version,ecc.errors.uncorrected.volatile,ecc.errors.uncorrected.aggregate"

func (p *IluvatarProber) Probe(ctx context.Context) ([]proto.GPUInfo, error) {
	_, err := lookCLI("ixsmi")
	return probeCards(ctx, accelerator.VendorIluvatar, p.hostRoot, err == nil, p.list, &p.seen)
}

// list is the cards ixsmi lists.
func (p *IluvatarProber) list(ctx context.Context) ([]proto.GPUInfo, error) {
	out, err := queryIluvatar(ctx, "--query-gpu="+iluvatarInfoFields, "--format=csv,noheader,nounits")
	if err != nil {
		return nil, err
	}
	return parseIluvatarInfo(out)
}

func (p *IluvatarProber) DriverVersion(ctx context.Context) string {
	out, err := queryIluvatar(ctx, "--query-gpu=driver_version", "--format=csv,noheader,nounits")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if v := strings.TrimSpace(line); v != "" {
			return v
		}
	}
	return ""
}

func (p *IluvatarProber) Topology(context.Context) string { return "" }

func (p *IluvatarProber) Metrics(ctx context.Context) ([]Metric, error) {
	const fields = "index,uuid,memory.used,memory.total,utilization.gpu,temperature.gpu,gpu.power.draw"
	out, err := queryIluvatar(ctx, "--query-gpu="+fields, "--format=csv,noheader,nounits")
	if err != nil {
		return nil, err
	}
	return parseIluvatarMetrics(out)
}

// RuntimeInjection refuses every request: no runtime is verified for these
// cards, so a workload that asks for one is told so rather than started.
func (p *IluvatarProber) RuntimeInjection(indexes []int) RuntimeInjection {
	if len(indexes) == 0 {
		return RuntimeInjection{}
	}
	return RuntimeInjection{UnsupportedReason: "Iluvatar cards are monitored only; no workload runtime is verified for them"}
}

func queryIluvatar(ctx context.Context, args ...string) (string, error) {
	return queryLogged(ctx, accelerator.VendorIluvatar, "ixsmi", args...)
}

// parseIluvatarInfo reads the rows of iluvatarInfoFields. A row with the
// wrong number of fields, or an index or PCI address that repeats, refuses
// the whole listing: a truncated answer is not a complete inventory.
func parseIluvatarInfo(out string) ([]proto.GPUInfo, error) {
	rows, err := parseIluvatarCSV(out, 9)
	if err != nil {
		return nil, err
	}
	seenIndex := make(map[int]bool, len(rows))
	seenBDF := make(map[string]bool, len(rows))
	gpus := make([]proto.GPUInfo, 0, len(rows))
	for _, f := range rows {
		idx, err := strconv.Atoi(f[0])
		if err != nil {
			return nil, fmt.Errorf("ixsmi index %q: %w", f[0], err)
		}
		bdf := accelerator.NormalizeBDF(f[3])
		if seenIndex[idx] || seenBDF[bdf] {
			return nil, fmt.Errorf("ixsmi listed index %d or PCI %s twice", idx, bdf)
		}
		seenIndex[idx], seenBDF[bdf] = true, true
		memMiB, _ := strconv.ParseInt(f[4], 10, 64)
		name := accelerator.NormalizeGPUName(f[1])
		gpu := proto.GPUInfo{
			Index: idx, UUID: f[2], Name: name, ArchID: name,
			MemoryTotalBytes: memMiB * 1024 * 1024, Vendor: accelerator.VendorIluvatar,
			PCIeBDF: bdf, NUMANode: numaForBDF(bdf), DriverVersion: f[6],
			PowerLimitWatts: iluvatarNumber(f[5]),
		}
		code, evidence := iluvatarHealth(f[7], f[8])
		SetCardFinding(&gpu, code, evidence)
		gpus = append(gpus, gpu)
	}
	return gpus, nil
}

// iluvatarHealth reads the uncorrected memory errors ixsmi reports. A
// volatile count is one this boot; an aggregate one is lifetime history,
// which is a warning the card still serves through (HealthLevel).
func iluvatarHealth(volatile, aggregate string) (string, []accelerator.HealthField) {
	var evidence []accelerator.HealthField
	code := ""
	if iluvatarNumber(volatile) > 0 {
		code = accelerator.HealthMemoryUncorrectable
		evidence = append(evidence, accelerator.HealthField{Name: "ecc.errors.uncorrected.volatile", Value: volatile})
	}
	if code == "" && iluvatarNumber(aggregate) > 0 {
		code = accelerator.HealthMemoryErrorHistory
		evidence = append(evidence, accelerator.HealthField{Name: "ecc.errors.uncorrected.aggregate", Value: aggregate})
	}
	return code, evidence
}

// parseIluvatarMetrics reads the rows of the Metrics query. Memory is in
// MiB, as ixsmi prints it without units, and is stored in bytes.
func parseIluvatarMetrics(out string) ([]Metric, error) {
	rows, err := parseIluvatarCSV(out, 7)
	if err != nil {
		return nil, err
	}
	metrics := make([]Metric, 0, len(rows))
	for _, f := range rows {
		idx, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		m := Metric{Index: idx, UUID: f[1], Vendor: accelerator.VendorIluvatar, Values: map[string]float64{}}
		setIluvatarMetric(m.Values, "gpuworks_gpu_memory_used_bytes", f[2], 1024*1024)
		setIluvatarMetric(m.Values, "gpuworks_gpu_memory_total_bytes", f[3], 1024*1024)
		setIluvatarMetric(m.Values, "gpuworks_gpu_utilization", f[4], 1)
		setIluvatarMetric(m.Values, "gpuworks_gpu_temperature_celsius", f[5], 1)
		setIluvatarMetric(m.Values, "gpuworks_gpu_power_watts", f[6], 1)
		metrics = append(metrics, m)
	}
	return metrics, nil
}

// parseIluvatarCSV splits ixsmi's csv output into rows of exactly width
// fields, failing on any row that does not have them.
func parseIluvatarCSV(out string, width int) ([][]string, error) {
	r := csv.NewReader(strings.NewReader(out))
	r.TrimLeadingSpace = true
	r.FieldsPerRecord = width
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("ixsmi output: %w", err)
	}
	for i := range rows {
		for j := range rows[i] {
			rows[i][j] = strings.TrimSpace(rows[i][j])
		}
	}
	return rows, nil
}

// iluvatarNumber reads one ixsmi value; "N/A" and anything else
// non-numeric read as zero, the same as an absent field.
func iluvatarNumber(value string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		return 0
	}
	return v
}

func setIluvatarMetric(dst map[string]float64, name, value string, scale float64) {
	if v, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil {
		dst[name] = v * scale
	} else {
		slog.Debug("ixsmi value not numeric", "metric", name, "value", value)
	}
}
