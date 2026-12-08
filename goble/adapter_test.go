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
