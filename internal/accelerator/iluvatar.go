package accelerator

// iluvatarVendor is Iluvatar Corex (天数智芯). PCI identity measured
// 2026-12-07 on this host: MR-V100 1e3e:0002 class 0x1200 bound to iluvatar
// (16 cards, ixsmi 5.0.0). No runtime is declared: the cards are found and
// monitored only until a workload path is verified on real hardware.
var iluvatarVendor = vendorSpec{
	id:           VendorIluvatar,
	brand:        "Iluvatar",
	frameworks:   []string{"corex"},
	named:        contains("iluvatar", "corex"),
	precedence:   80,
	namePrefixes: []string{"iluvatar"},
	domestic:     true,

	tool:          "ixsmi",
	detectCommand: "ixsmi",
	pciID:         0x1e3e,
	pci: &pciVendor{
		baseClasses: []uint32{pciBaseClassAccelerators},
		drivers:     []string{"iluvatar"},
	},
	pciModels: []PCIModel{
		{Device: 0x0002, Name: "MR-V100", Provenance: "ixsmi on this host, 2026-12-07: all sixteen cards it serves"},
	},
}
