package tinygo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/teslamotors/vehicle-command/pkg/protocol"
	"github.com/zlymeda/tzla-ble"
	"tinygo.org/x/bluetooth"
)

const connectGracePeriod = 5 * time.Second

var ErrAdapterInvalidID = protocol.NewError("the bluetooth adapter ID is invalid", false, false)

func NewAdapter(id string) (ble.Adapter, error) {
	device, err := newAdapter(id)
	if err != nil {
		return nil, fmt.Errorf("ble: failed to create device: %s", err)
	}
	if err = device.Enable(); err != nil {
		return nil, fmt.Errorf("ble: failed to enable device: %s", err)
	}

	if id == "" {
		id = "hci0"
	}
	return &adapter{
		device: device,
		id:     id,
	}, nil
}

type adapter struct {
	device *bluetooth.Adapter
	id     string
}

// Reset rebuilds the underlying Bluetooth adapter state in-process. The
// tinygo adapter requires Enable after Reset before it can be used again.
//
// A previous scan can leave BlueZ holding a discovery session that tinygo's
// StopScan can no longer reach once its scan state was cleared; until it is
// stopped directly, every StartDiscovery fails with "Operation already in
// progress".
func (s *adapter) Reset() error {
	_ = s.device.StopScan()
	if err := s.stopBluezDiscovery(); err != nil {
		slog.Warn("ble: failed to stop stuck bluez discovery", slog.Any("err", err))
	}

	if err := s.device.Reset(); err != nil {
		return fmt.Errorf("ble: failed to reset device: %w", err)
	}
	if err := s.device.Enable(); err != nil {
		return fmt.Errorf("ble: failed to enable device after reset: %w", err)
	}
	return nil
}

func (s *adapter) stopBluezDiscovery() error {
	bus, err := dbus.SystemBus()
	if err != nil {
		return fmt.Errorf("ble: system bus unavailable: %w", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	return bus.Object("org.bluez", dbus.ObjectPath("/org/bluez/"+s.id)).
		CallWithContext(ctx, "org.bluez.Adapter1.StopDiscovery", 0).Err
}

func isInProgressErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "in progress") || strings.Contains(msg, "inprogress")
}

func (s *adapter) ScanBeacon(ctx context.Context, name string) (*ble.Beacon, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	stopScan := func() {
		err := s.device.StopScan()
		if err != nil {
			if strings.Contains(err.Error(), "no scan in progress") {
				return
			}
			if strings.Contains(err.Error(), "not calling Scan function") {
				return
			}
			slog.Warn("ble: failed to stop scan", slog.Any("error", err))
		}
	}

	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		<-scanCtx.Done()
		stopScan()
	}()

	resultCh := make(chan *ble.Beacon, 1)
	adCount := 0
	scan := func() error {
		return s.device.Scan(func(_ *bluetooth.Adapter, a bluetooth.ScanResult) {
			adCount++
			if a.LocalName() == name {
				select {
				case resultCh <- advertisementToBeacon(a):
				default:
				}
				stopScan()
			}
		})
	}
	err := scan()
	if isInProgressErr(err) {
		if derr := s.stopBluezDiscovery(); derr != nil {
			slog.Warn("ble: failed to clear stuck bluez discovery", slog.Any("err", derr))
		}
		err = scan()
	}
	stopScan()

	select {
	case r := <-resultCh:
		return r, nil
	default:
	}

	if err != nil {
		if adCount == 0 {
			return nil, fmt.Errorf("%w: %v", ble.ErrNoBleActivity, err)
		}
		return nil, err
	}

	if adCount == 0 {
		return nil, fmt.Errorf("%w: %v", ble.ErrNoBleActivity, scanCtx.Err())
	}
	return nil, scanCtx.Err()
}

// ScanAll scans for all BLE advertisements until ctx expires and returns the
// unique devices seen (by address, strongest RSSI kept). It reports
// ErrNoBleActivity when no advertisement was received at all — a sign the
// adapter is powered off or broken rather than the environment being empty.
func (s *adapter) ScanAll(ctx context.Context) ([]*ble.Beacon, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	stopScan := func() {
		err := s.device.StopScan()
		if err != nil {
			if strings.Contains(err.Error(), "no scan in progress") {
				return
			}
			if strings.Contains(err.Error(), "not calling Scan function") {
				return
			}
			slog.Warn("ble: failed to stop scan", slog.Any("error", err))
		}
	}

	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		<-scanCtx.Done()
		stopScan()
	}()

	seen := make(map[string]*ble.Beacon)
	var mu sync.Mutex
	scan := func() error {
		return s.device.Scan(func(_ *bluetooth.Adapter, a bluetooth.ScanResult) {
			b := advertisementToBeacon(a)
			mu.Lock()
			if existing, ok := seen[b.Address]; !ok || b.RSSI > existing.RSSI {
				seen[b.Address] = b
			}
			mu.Unlock()
		})
	}
	err := scan()
	if isInProgressErr(err) {
		if derr := s.stopBluezDiscovery(); derr != nil {
			slog.Warn("ble: failed to clear stuck bluez discovery", slog.Any("err", derr))
		}
		err = scan()
	}
	stopScan()

	mu.Lock()
	defer mu.Unlock()
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil, ctx.Err()
	}
	if len(seen) > 0 {
		return ble.SortedBeacons(seen), nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ble.ErrNoBleActivity, err)
	}
	return nil, ble.ErrNoBleActivity
}

func (s *adapter) Connect(ctx context.Context, beacon *ble.Beacon) (ble.Device, error) {
	if beacon == nil {
		return nil, errors.New("ble: beacon is nil")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	params := bluetooth.ConnectionParams{}
	if deadline, ok := ctx.Deadline(); ok {
		params.ConnectionTimeout = bluetooth.NewDuration(time.Until(deadline))
	}

	addr, err := parseAddress(beacon.Address)
	if err != nil {
		return nil, err
	}

	type connectResult struct {
		client bluetooth.Device
		err    error
	}

	ch := make(chan connectResult, 1)
	go func() {
		client, err := s.device.Connect(addr, params)
		select {
		case ch <- connectResult{client, err}:
		default:
			slog.Warn("ble adapter: Connect returned after caller gave up",
				slog.String("address", beacon.Address), slog.Any("err", err))
			if err == nil {
				_ = client.Disconnect()
			}
		}
	}()

	select {
	case res := <-ch:
		if res.err != nil {
			return nil, res.err
		}
		if err := ctx.Err(); err != nil {
			_ = res.client.Disconnect()
			return nil, err
		}
		return &device{client: &res.client}, nil

	case <-ctx.Done():
		select {
		case res := <-ch:
			if res.err != nil {
				return nil, res.err
			}
			_ = res.client.Disconnect()
			return nil, ctx.Err()

		case <-time.After(connectGracePeriod):
			slog.Warn("ble adapter stuck: Connect did not return after context cancellation",
				slog.String("address", beacon.Address))
			return nil, fmt.Errorf("ble: adapter stuck, connect did not return after cancel")
		}
	}
}

func (s *adapter) Close() error {
	s.device = nil
	return nil
}

func advertisementToBeacon(result bluetooth.ScanResult) *ble.Beacon {
	return &ble.Beacon{
		Address:     result.Address.String(),
		LocalName:   result.LocalName(),
		RSSI:        result.RSSI,
		Connectable: true,
	}
}
