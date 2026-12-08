package goble

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/teslamotors/vehicle-command/pkg/protocol"
	goble "github.com/zlymeda/go-ble"
	"github.com/zlymeda/tzla-ble"
)

var ErrAdapterInvalidID = protocol.NewError("the bluetooth adapter ID is invalid", false, false)

func NewAdapter(id string) (ble.Adapter, error) {
	device, err := newAdapter(id)
	if err != nil {
		return nil, err
	}

	return &adapter{
		device: device,
		id:     id,
	}, nil
}

type adapter struct {
	device goble.Device
	id     string
}

// Reset reopens the HCI device. A USB reset renumbers the adapter and leaves
// the old socket answering every scan with "broken pipe"; only a new device,
// resolved again when id is "auto", recovers it. A failed reopen (bluetoothd
// can power the adapter up between go-ble's down and bind) leaves it closed for
// the next call to retry.
func (s *adapter) Reset() error {
	if s.device != nil {
		_ = s.device.Stop()
		s.device = nil
	}
	_, err := s.open()
	return err
}

func (s *adapter) open() (goble.Device, error) {
	if s.device != nil {
		return s.device, nil
	}
	device, err := newAdapter(s.id)
	if err != nil {
		return nil, fmt.Errorf("ble: failed to reopen adapter: %w", err)
	}
	s.device = device
	return device, nil
}

func (s *adapter) ScanBeacon(ctx context.Context, name string) (*ble.Beacon, error) {
	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// go-ble calls the handler from a goroutine per advertising report.
	var mu sync.Mutex
	var result *ble.Beacon
	adCount := 0
	done := false

	fn := func(a goble.Advertisement) {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return
		}
		adCount++
		if name != a.LocalName() {
			return
		}

		result = advertisementToBeacon(a)
		cancel()
	}

	device, err := s.open()
	if err != nil {
		return nil, err
	}
	err = device.Scan(scanCtx, false, fn)
	mu.Lock()
	defer mu.Unlock()
	done = true
	if result != nil {
		return result, nil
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
// unique devices seen (by address, see mergeBeacon). It reports
// ErrNoBleActivity when no advertisement was received at all — a sign the
// adapter is powered off or broken rather than the environment being empty.
func (s *adapter) ScanAll(ctx context.Context) ([]*ble.Beacon, error) {
	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var mu sync.Mutex
	seen := make(map[string]*ble.Beacon)
	done := false
	fn := func(a goble.Advertisement) {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return
		}
		mergeBeacon(seen, advertisementToBeacon(a))
	}

	device, err := s.open()
	if err != nil {
		return nil, err
	}
	err = device.Scan(scanCtx, true, fn)
	mu.Lock()
	defer mu.Unlock()
	done = true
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
	dev, err := s.open()
	if err != nil {
		return nil, err
	}
	type dialResult struct {
		client goble.Client
		err    error
	}

	ch := make(chan dialResult, 1)
	go func() {
		client, err := dev.Dial(ctx, goble.NewAddr(beacon.Address))
		select {
		case ch <- dialResult{client, err}:
		default:
			// Nobody is reading — Connect already returned due to timeout.
			// Close the client if we got one to avoid resource leaks.
			slog.Warn("ble adapter: Dial returned after Connect gave up",
				slog.String("address", beacon.Address), slog.Any("err", err))
			if client != nil {
				_ = client.CancelConnection()
			}
		}
	}()

	select {
	case res := <-ch:
		if res.err != nil {
			return nil, res.err
		}
		if err := ctx.Err(); err != nil {
			_ = res.client.CancelConnection()
			return nil, err
		}
		return &device{client: res.client}, nil

	case <-ctx.Done():
		// Context expired — give Dial a grace period to finish cancelDial.
		select {
		case res := <-ch:
			if res.err != nil {
				return nil, res.err
			}
			_ = res.client.CancelConnection()
			return nil, ctx.Err()

		case <-time.After(5 * time.Second):
			slog.Warn("ble adapter stuck: Dial did not return after context cancellation",
				slog.String("address", beacon.Address))
			return nil, fmt.Errorf("ble: adapter stuck, dial did not return after cancel")
		}
	}
}

func (s *adapter) Close() error {
	if s.device == nil {
		return nil
	}

	device := s.device
	s.device = nil
	return device.Stop()
}

// mergeBeacon keeps the strongest RSSI per address, but not at the cost of the
// name: a car sends its name only in the scan response to a connectable
// advertisement, and also sends unnamed non-connectable ones that a close
// node hears stronger, which hid the car from every lookup by name.
func mergeBeacon(seen map[string]*ble.Beacon, b *ble.Beacon) {
	existing, ok := seen[b.Address]
	if !ok {
		seen[b.Address] = b
		return
	}
	if b.RSSI > existing.RSSI {
		existing.RSSI = b.RSSI
	}
	if b.LocalName != "" {
		existing.LocalName = b.LocalName
	}
	existing.Connectable = existing.Connectable || b.Connectable
}

func advertisementToBeacon(a goble.Advertisement) *ble.Beacon {
	return &ble.Beacon{
		Address:     a.Addr().String(),
		LocalName:   a.LocalName(),
		RSSI:        int16(a.RSSI()),
		Connectable: a.Connectable(),
	}
}
