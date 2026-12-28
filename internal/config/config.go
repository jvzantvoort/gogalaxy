// Package config defines the gogalaxy configuration and loads it through viper.
//
// Values are resolved (highest priority first) from command line flags,
// GOGALAXY_* environment variables, the configuration file and the defaults
// below. Nested keys map to environment variables by replacing dots with
// underscores, e.g. storage.path -> GOGALAXY_STORAGE_PATH.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/viper"
)

// EnvPrefix is the prefix of environment variables read by gogalaxy.
const EnvPrefix = "GOGALAXY"

// Config is the complete runtime configuration.
type Config struct {
	Server  ServerConfig  `mapstructure:"server"`
	API     APIConfig     `mapstructure:"api"`
	Storage StorageConfig `mapstructure:"storage"`
	Content ContentConfig `mapstructure:"content"`
	Auth    AuthConfig    `mapstructure:"auth"`
	Mirror  MirrorConfig  `mapstructure:"mirror"`
	Backup  BackupConfig  `mapstructure:"backup"`
	Log     LogConfig     `mapstructure:"log"`

	// Unknown lists settings that do not exist, such as misspelled ones.
	Unknown []string `mapstructure:"-"`
}

// ServerConfig controls the HTTP listener.
type ServerConfig struct {
	Listen string `mapstructure:"listen"`
	// PublicURL is the externally visible base URL (scheme://host[:port]) used
	// for absolute links such as download URLs. When empty it is derived from
	// the request, honouring X-Forwarded-Proto and X-Forwarded-Host.
	PublicURL       string        `mapstructure:"public_url"`
	TLSCert         string        `mapstructure:"tls_cert"`
	TLSKey          string        `mapstructure:"tls_key"`
	ReadTimeout     time.Duration `mapstructure:"read_timeout"`
	WriteTimeout    time.Duration `mapstructure:"write_timeout"`
	ShutdownTimeout time.Duration `mapstructure:"shutdown_timeout"`
	// SecretKey signs short-lived role download URLs. A random key is
	// generated at start-up when empty.
	SecretKey string `mapstructure:"secret_key"`
	// TrustedProxies lists the addresses and networks of reverse proxies,
	// whose X-Forwarded-For header is used to identify clients.
	TrustedProxies []string `mapstructure:"trusted_proxies"`
}

// ProxyPrefixes returns the parsed TrustedProxies.
func (c *ServerConfig) ProxyPrefixes() []netip.Prefix {
	p, _ := parsePrefixes(c.TrustedProxies) // checked by Validate
	return p
}

func parsePrefixes(in []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(in))
	for _, s := range in {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			ip, err := netip.ParseAddr(s)
			if err != nil {
				return nil, fmt.Errorf("invalid address or network %q", s)
			}
			p = netip.PrefixFrom(ip, ip.BitLen())
		}
		out = append(out, p)
	}
	return out, nil
}

// APIConfig controls the shape of the galaxy API.
type APIConfig struct {
	// Prefix is the API root path, galaxy_ng uses /api/galaxy.
	Prefix string `mapstructure:"prefix"`
	// ReportedVersion is the galaxy_ng version advertised to clients.
	ReportedVersion string `mapstructure:"reported_version"`
}

// StorageConfig selects and configures the storage driver.
type StorageConfig struct {
	Driver string `mapstructure:"driver"`
	Path   string `mapstructure:"path"`
	// Index keeps an in-memory collection index in the server, for drivers
	// that support change tracking.
	Index bool `mapstructure:"index"`
	// Options carries driver specific settings.
	Options map[string]any `mapstructure:"options"`
}

// ContentConfig controls content handling.
type ContentConfig struct {
	// Repositories lists the collection repositories (distributions) served.
	Repositories []string `mapstructure:"repositories"`
	// DefaultRepository is served under <prefix>/v3/.
	DefaultRepository string `mapstructure:"default_repository"`
	// UploadRepository receives uploads made outside a content/<repo>/ path.
	UploadRepository string `mapstructure:"upload_repository"`
	// AutoCreateNamespaces creates missing namespaces on upload, owned by the uploader.
	AutoCreateNamespaces bool `mapstructure:"auto_create_namespaces"`
	// MaxUploadSize is the maximum accepted artifact size in bytes.
	MaxUploadSize int64 `mapstructure:"max_upload_size"`
	// EnableLegacyRoles enables the v1 (roles) API.
	EnableLegacyRoles bool `mapstructure:"enable_legacy_roles"`
}

// AuthConfig controls authentication.
type AuthConfig struct {
	// Backends lists the authenticators tried in order.
	Backends []string `mapstructure:"backends"`
	// AnonymousRead allows unauthenticated browsing and downloading.
	AnonymousRead bool `mapstructure:"anonymous_read"`
	// Options carries backend specific settings, keyed by backend name.
	Options map[string]map[string]any `mapstructure:"options"`
}

// MirrorConfig holds the defaults of mirrored collections and roles.
type MirrorConfig struct {
	// Source is the URL of the Galaxy server to mirror from.
	Source string `mapstructure:"source"`
	// Interval is the time between checks, see ParseInterval.
	Interval string `mapstructure:"interval"`
	// Versions is the number of latest versions to mirror.
	Versions int `mapstructure:"versions"`
	// TestInterval is the time between tests whether the sources work.
	TestInterval string `mapstructure:"test_interval"`
}

// BackupConfig controls backups.
type BackupConfig struct {
	// Path is the backup directory; empty selects "backups" in storage.path.
	Path string `mapstructure:"path"`
}

// ParseInterval parses the interval of a mirror or backup: a Go duration such as 12h, or a
// number of days (1d) or weeks (2w). The minimum is one minute.
func ParseInterval(s string) (time.Duration, error) {
	var d time.Duration
	var err error
	unit := map[byte]time.Duration{'d': 24 * time.Hour, 'w': 7 * 24 * time.Hour}
	if s != "" && unit[s[len(s)-1]] != 0 {
		var n uint64
		n, err = strconv.ParseUint(s[:len(s)-1], 10, 12) // up to 78 years
		d = time.Duration(n) * unit[s[len(s)-1]]         //nolint:gosec // at most 12 bits
	} else {
		d, err = time.ParseDuration(s)
	}
	if err != nil {
		return 0, fmt.Errorf("invalid interval %q, expected e.g. 12h, 1d or 2w", s)
	}
	if d < time.Minute {
		return 0, fmt.Errorf("invalid interval %q, the minimum is 1m", s)
	}
	return d, nil
}

// LogConfig controls logging.
type LogConfig struct {
	Level  string `mapstructure:"level"`
	Format string `mapstructure:"format"`
}

// SetDefaults registers the default values on v.
func SetDefaults(v *viper.Viper) {
	v.SetDefault("server.listen", ":8000")
	v.SetDefault("server.public_url", "")
	v.SetDefault("server.tls_cert", "")
	v.SetDefault("server.tls_key", "")
	v.SetDefault("server.read_timeout", "5m")
	v.SetDefault("server.write_timeout", "5m")
	v.SetDefault("server.shutdown_timeout", "15s")
	v.SetDefault("server.secret_key", "")
	v.SetDefault("server.trusted_proxies", []string{})

	v.SetDefault("api.prefix", "/api/galaxy")
	v.SetDefault("api.reported_version", "")

	v.SetDefault("storage.driver", "file")
	v.SetDefault("storage.path", "") // required by the file driver
	v.SetDefault("storage.index", true)

	v.SetDefault("content.repositories", []string{"published"})
	v.SetDefault("content.default_repository", "published")
	v.SetDefault("content.upload_repository", "published")
	v.SetDefault("content.auto_create_namespaces", false)
	v.SetDefault("content.max_upload_size", 100*1024*1024)
	v.SetDefault("content.enable_legacy_roles", true)

	v.SetDefault("auth.backends", []string{"token", "basic"})
	v.SetDefault("auth.anonymous_read", true)

	v.SetDefault("mirror.source", "https://galaxy.ansible.com")
	v.SetDefault("mirror.interval", "1w")
	v.SetDefault("mirror.versions", 3)
	v.SetDefault("mirror.test_interval", "15m")

	v.SetDefault("backup.path", "")

	v.SetDefault("log.level", "info")
	v.SetDefault("log.format", "text")
}

// Init prepares v: defaults, environment binding and the configuration file.
// When file is empty the standard locations are searched and a missing file
// is not an error.
func Init(v *viper.Viper, file string) error {
	SetDefaults(v)
	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	if file != "" {
		v.SetConfigFile(file)
	} else {
		v.SetConfigName("gogalaxy")
		v.AddConfigPath(".")
		if dir, err := os.UserConfigDir(); err == nil {
			v.AddConfigPath(filepath.Join(dir, "gogalaxy"))
		}
		v.AddConfigPath("/etc/gogalaxy")
	}
	if err := v.ReadInConfig(); err != nil {
		var notFound viper.ConfigFileNotFoundError
		if file != "" || !errors.As(err, &notFound) {
			if name := v.ConfigFileUsed(); name != "" && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("reading configuration %s: %w", name, err)
			}
			return fmt.Errorf("reading configuration: %w", err)
		}
	}
	return nil
}

// Load decodes v into a validated Config.
func Load(v *viper.Viper) (*Config, error) {
	var c Config
	var meta mapstructure.Metadata
	if err := v.Unmarshal(&c, func(d *mapstructure.DecoderConfig) { d.Metadata = &meta }); err != nil {
		return nil, fmt.Errorf("decoding configuration: %w", err)
	}
	c.Unknown = meta.Unused
	sort.Strings(c.Unknown)
	c.normalize()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) normalize() {
	c.API.Prefix = "/" + strings.Trim(c.API.Prefix, "/")
	c.Server.PublicURL = strings.TrimRight(c.Server.PublicURL, "/")
	c.Server.TrustedProxies = splitList(c.Server.TrustedProxies)
	c.Auth.Backends = splitList(c.Auth.Backends)
	c.Content.Repositories = splitList(c.Content.Repositories)
}

// splitList accepts both proper lists and a single comma separated string,
// which is what environment variables produce.
func splitList(in []string) []string {
	var out []string
	for _, s := range in {
		for _, p := range strings.Split(s, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// Validate checks the configuration for consistency.
func (c *Config) Validate() error {
	if c.API.Prefix == "/" {
		return fmt.Errorf("api.prefix must not be empty")
	}
	if len(c.Content.Repositories) == 0 {
		return fmt.Errorf("content.repositories must list at least one repository")
	}
	for _, r := range []string{c.Content.DefaultRepository, c.Content.UploadRepository} {
		if !c.HasRepository(r) {
			return fmt.Errorf("repository %q is not listed in content.repositories", r)
		}
	}
	if _, _, err := net.SplitHostPort(c.Server.Listen); err != nil {
		return fmt.Errorf("invalid server.listen %q, expected e.g. :8000 or 127.0.0.1:8000", c.Server.Listen)
	}
	if (c.Server.TLSCert == "") != (c.Server.TLSKey == "") {
		return fmt.Errorf("server.tls_cert and server.tls_key must be set together")
	}
	if _, err := parsePrefixes(c.Server.TrustedProxies); err != nil {
		return fmt.Errorf("server.trusted_proxies: %w", err)
	}
	if _, err := ParseInterval(c.Mirror.Interval); err != nil {
		return fmt.Errorf("mirror.interval: %w", err)
	}
	if _, err := ParseInterval(c.Mirror.TestInterval); err != nil {
		return fmt.Errorf("mirror.test_interval: %w", err)
	}
	if c.Mirror.Versions < 1 {
		return fmt.Errorf("mirror.versions must be at least 1")
	}
	return nil
}

// HasRepository reports whether name is a configured repository.
func (c *Config) HasRepository(name string) bool {
	for _, r := range c.Content.Repositories {
		if r == name {
			return true
		}
	}
	return false
}

// ReportedVersion returns the galaxy_ng version advertised to clients.
func (c *Config) ReportedVersion(fallback string) string {
	if c.API.ReportedVersion != "" {
		return c.API.ReportedVersion
	}
	return fallback
}
