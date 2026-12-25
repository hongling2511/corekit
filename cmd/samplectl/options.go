package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"github.com/spf13/pflag"

	"github.com/hongling2511/corekit/config"
)

const (
	envPrefix = "SAMPLECTL"
	configEnv = envPrefix + "_CONFIG" // names the configuration file, as --config does
)

// options say which service to call and as whom. Each comes from its flag,
// else SAMPLECTL_SERVER or SAMPLECTL_TOKEN, else the configuration file,
// where login keeps both.
type options struct {
	Server string `mapstructure:"server" json:"server"`
	Token  string `mapstructure:"token" secret:"true" json:"token"`
}

func (o *options) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.Server, "server", o.Server, "base URL of the service")
	fs.StringVar(&o.Token, "token", o.Token, "token to call it with; other users of this machine can see flags, prefer "+envPrefix+"_TOKEN or login")
}

func (o *options) Complete() error { return nil }

func (o *options) Validate() error {
	if u, err := url.Parse(o.Server); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return errors.New("server: must be a URL such as https://api.example.com")
	}
	return nil
}

func newOptions() *options { return &options{Server: "http://localhost:8080"} }

// configPath returns the configuration file: the one flag or configEnv
// names, else the user's own.
func configPath(flag string) (string, error) {
	if flag != "" {
		return flag, nil
	}
	if p := os.Getenv(configEnv); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find the configuration file: %w; name one with --config", err)
	}
	return filepath.Join(dir, "samplectl", "config.json"), nil
}

// load completes o, whose flags are in flags, from the environment and the
// file at path, if there is one. The file's token goes only to the file's
// server, never to another one named by a flag or the environment.
func (o *options) load(ctx context.Context, path string, flags *pflag.FlagSet) error {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		path = ""
	}
	saved := newOptions()
	if path != "" {
		if err := config.Load(ctx, saved, config.Source{File: path}); err != nil {
			return err
		}
	}
	if err := config.Load(ctx, o, config.Source{File: path, EnvPrefix: envPrefix, Flags: flags}); err != nil {
		return err
	}
	if o.Token == saved.Token && o.Server != saved.Server {
		o.Token = ""
	}
	return nil
}

// save writes o to the file at path, readable by its owner only.
func (o *options) save(path string) error {
	b, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// CreateTemp makes the file 0600; the rename replaces the old one whole.
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }() // fails once renamed
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
