package config

import (
	"os"
	"strings"

	log "github.com/Kaese72/huemie-lib/logging"
	"github.com/pkg/errors"
	"github.com/spf13/viper"
)

type DatabaseConfig struct {
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	User     string `mapstructure:"user"`
	Password string `mapstructure:"password"`
	Database string `mapstructure:"database"`
}

func (c DatabaseConfig) Validate() error {
	if c.Host == "" {
		return errors.New("must supply database host")
	}
	if c.User == "" {
		return errors.New("must supply database user")
	}
	if c.Password == "" {
		return errors.New("must supply database password")
	}
	return nil
}

type EventConfig struct {
	DeviceUpdatesTopic string `mapstructure:"device-updates"`
	ConnectionString   string `mapstructure:"connectionString"`
}

func (c EventConfig) Validate() error {
	if c.DeviceUpdatesTopic == "" {
		return errors.New("must supply event device updates topic")
	}
	if c.ConnectionString == "" {
		return errors.New("must supply event connection string")
	}
	return nil
}

type DeviceStoreConfig struct {
	URL string `mapstructure:"url"`
}

func (c DeviceStoreConfig) Validate() error {
	if c.URL == "" {
		return errors.New("must supply device store URL")
	}
	return nil
}

type AuthConfig struct {
	RSAPublicKeyPath string `mapstructure:"rsa-public-key-path"`
	// InternalURL is the authentication service's internal listener, e.g.
	// http://authentication:8081. When set, API tokens are accepted and
	// looked up there; when empty, only use tokens are.
	InternalURL string `mapstructure:"internal-url"`
	// ServiceAccountTokenPath is this pod's projected, audience-bound
	// ServiceAccount token, presented to the authentication service when
	// looking an API token up.
	ServiceAccountTokenPath string `mapstructure:"service-account-token-path"`
}

type TriggerLogConfig struct {
	// RetentionDays is how long rule-state keeps trigger log entries; 0 keeps
	// them forever.
	RetentionDays int `mapstructure:"retention-days"`
}

type Config struct {
	Database    DatabaseConfig    `mapstructure:"database"`
	Event       EventConfig       `mapstructure:"event"`
	DeviceStore DeviceStoreConfig `mapstructure:"device-store"`
	Auth        AuthConfig        `mapstructure:"auth"`
	TriggerLog  TriggerLogConfig  `mapstructure:"triggerlog"`
}

func (c Config) Validate() error {
	if err := c.Database.Validate(); err != nil {
		return err
	}
	if err := c.Event.Validate(); err != nil {
		return err
	}
	if err := c.DeviceStore.Validate(); err != nil {
		return err
	}
	return nil
}

var Loaded Config

func init() {
	// We have elected not to use AutomaticEnv() because of https://github.com/spf13/viper/issues/584
	// Set replaces to allow keys like "database.host" → DATABASE_HOST
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))

	// Database
	viper.BindEnv("database.host")
	viper.BindEnv("database.port")
	viper.SetDefault("database.port", 3306)
	viper.BindEnv("database.user")
	viper.BindEnv("database.password")
	viper.BindEnv("database.database")
	viper.SetDefault("database.database", "itttorchestrator")

	// Event streaming
	viper.BindEnv("event.device-updates")
	viper.SetDefault("event.device-updates", "deviceUpdates")
	viper.BindEnv("event.connectionstring")

	// Device store
	viper.BindEnv("device-store.url")
	viper.SetDefault("device-store.url", "http://device-store-internal:8081")

	// Authentication service public key (RS256 use-token verification; api mode only)
	viper.BindEnv("auth.rsa-public-key-path")
	// API token introspection (optional; see AuthConfig.InternalURL)
	viper.BindEnv("auth.internal-url")
	viper.BindEnv("auth.service-account-token-path")
	viper.SetDefault("auth.service-account-token-path", "/var/run/secrets/tokens/authentication-internal")

	// Trigger log retention (rule-state mode only)
	viper.BindEnv("triggerlog.retention-days")
	viper.SetDefault("triggerlog.retention-days", 30)

	if err := viper.Unmarshal(&Loaded); err != nil {
		log.Error(err.Error(), map[string]interface{}{})
		os.Exit(1)
	}
}
