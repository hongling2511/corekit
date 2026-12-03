package grpcx

import "github.com/spf13/pflag"

// Options is the gRPC server options block. Embed it in an options object
// under the key "grpc"; its flag is --grpc.addr.
type Options struct {
	// Addr is the listen address, host:port; empty serves no gRPC.
	Addr string `mapstructure:"addr"`
}

// NewOptions returns the default gRPC options: no gRPC server.
func NewOptions() *Options { return &Options{} }

// Enabled reports whether a gRPC server is configured.
func (o *Options) Enabled() bool { return o.Addr != "" }

// AddFlags declares the block's flags on fs.
func (o *Options) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.Addr, "grpc.addr", o.Addr, "gRPC listen address, host:port; empty serves no gRPC")
}

// Complete does nothing; the block has no derived fields.
func (o *Options) Complete() error { return nil }

// Validate does nothing: any address is checked when the server listens.
func (o *Options) Validate() error { return nil }
