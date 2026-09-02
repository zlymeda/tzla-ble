package ble

import (
	"context"
	"io"
)

type Beacon struct {
	Address     string
	LocalName   string
	RSSI        int16
	Connectable bool
}

type Adapter interface {
	ScanBeacon(ctx context.Context, name string) (*Beacon, error)
	ScanAll(ctx context.Context) ([]*Beacon, error)
	Connect(ctx context.Context, beacon *Beacon) (Device, error)
	Close() error
}

// AdapterResetter is implemented by adapters that can recover their
// underlying Bluetooth state without restarting the Bluetooth service.
type AdapterResetter interface {
	Reset() error
}

type Device interface {
	Service(ctx context.Context, uuid string) (Service, error)
	Close() error
}

type Service interface {
	Rx(uuid string, callback func(buf []byte)) (cancel func() error, err error)
	Tx(uuid string) (Writer, error)
}

type Writer interface {
	io.Writer
	MTU(rxMTU int) (txMTU int, err error)
}
