package goble

import (
	"testing"

	"github.com/zlymeda/tzla-ble"
)

func TestMergeBeaconKeepsNameFromWeakerScanResponse(t *testing.T) {
	seen := map[string]*ble.Beacon{}
	mergeBeacon(seen, &ble.Beacon{Address: "98:04", LocalName: "Sa445f8177d45c656C", RSSI: -63, Connectable: true})
	mergeBeacon(seen, &ble.Beacon{Address: "98:04", RSSI: -55})

	got := seen["98:04"]
	if got.LocalName != "Sa445f8177d45c656C" || !got.Connectable || got.RSSI != -55 {
		t.Fatalf("got %+v, want name and connectable kept with RSSI -55", got)
	}
}

func TestMergeBeaconTakesNameArrivingLater(t *testing.T) {
	seen := map[string]*ble.Beacon{}
	mergeBeacon(seen, &ble.Beacon{Address: "98:04", RSSI: -55})
	mergeBeacon(seen, &ble.Beacon{Address: "98:04", LocalName: "Sa445f8177d45c656C", RSSI: -63, Connectable: true})

	got := seen["98:04"]
	if got.LocalName != "Sa445f8177d45c656C" || !got.Connectable || got.RSSI != -55 {
		t.Fatalf("got %+v, want name and connectable taken with RSSI -55", got)
	}
}

// 2026-12-08: a failed reopen left the device nil and the next scan panicked,
// restarting hp1's commander.
func TestAClosedAdapterFailsInsteadOfPanicking(t *testing.T) {
	a := &adapter{id: "hci15"}
	if _, err := a.ScanAll(t.Context()); err == nil {
		t.Skip("this host has hci15")
	}
	if _, err := a.ScanBeacon(t.Context(), "S"); err == nil {
		t.Fatal("scan on a closed adapter without hci15 succeeded")
	}
	if _, err := a.Connect(t.Context(), &ble.Beacon{Address: "98:04:ed:26:0f:f6"}); err == nil {
		t.Fatal("connect on a closed adapter without hci15 succeeded")
	}
}
