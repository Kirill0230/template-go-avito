package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"

	"github.com/Kirill0230/template-go-avito/internal/infra/resilience"
)

type Config struct {
	HTTP      HTTPConfig
	GRPCAddr  string
	Broker    BrokerConfig
	Positions PositionsConfig
	Push      PushConfig
	Cache     CacheConfig
	LogLevel  string

	DatabaseURL             string
	DatabaseMaxConns        int32
	DatabaseMinConns        int32
	DatabaseMaxConnLifetime time.Duration
	DatabaseConnectTimeout  time.Duration
	DatabaseQueryTimeout    time.Duration
}

type BrokerConfig struct {
	Retry          resilience.Policy
	RequestTimeout time.Duration
	CommandTimeout time.Duration
	Brokers        []string
	EventsTopic    string
	CommandsTopic  string
	DLQTopic       string
	Group          string
}

type PositionsConfig struct {
	CheckInterval time.Duration
	StaleAfter    time.Duration
	Workers       int
	QueueSize     int
	ScanBatchSize int
}

type PushConfig struct {
	Retry          resilience.Policy
	RPS            float64
	Burst          int
	GRPCAddr       string
	RequestTimeout time.Duration
}

type HTTPConfig struct {
	Addr              string
	ShutdownTimeout   time.Duration
	ReadTimeout       time.Duration
	ReadHeaderTimeout time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
}

func Load() (Config, error) {
	_ = godotenv.Load()

	var (
		cfg Config
		err error
	)

	cfg.HTTP.Addr, err = requireString("HTTP_ADDR")
	if err != nil {
		return Config{}, err
	}

	cfg.LogLevel, err = requireString("LOG_LEVEL")
	if err != nil {
		return Config{}, err
	}

	cfg.HTTP.ShutdownTimeout, err = requireDuration("SHUTDOWN_TIMEOUT")
	if err != nil {
		return Config{}, err
	}

	cfg.DatabaseURL, err = requireString("DATABASE_URL")
	if err != nil {
		return Config{}, err
	}

	cfg.DatabaseMaxConns, err = requireInt32("DATABASE_MAX_CONNS")
	if err != nil {
		return Config{}, err
	}

	cfg.DatabaseMinConns, err = requireInt32("DATABASE_MIN_CONNS")
	if err != nil {
		return Config{}, err
	}

	if cfg.DatabaseMaxConns <= 0 {
		return Config{}, fmt.Errorf("DATABASE_MAX_CONNS must be greater than zero")
	}
	if cfg.DatabaseMinConns < 0 {
		return Config{}, fmt.Errorf("DATABASE_MIN_CONNS must not be negative")
	}
	if cfg.DatabaseMinConns > cfg.DatabaseMaxConns {
		return Config{}, fmt.Errorf("DATABASE_MIN_CONNS must not exceed DATABASE_MAX_CONNS")
	}

	cfg.DatabaseMaxConnLifetime, err = requireDuration("DATABASE_MAX_CONN_LIFETIME")
	if err != nil {
		return Config{}, err
	}

	cfg.DatabaseConnectTimeout, err = requireDuration("DATABASE_CONNECT_TIMEOUT")
	if err != nil {
		return Config{}, err
	}

	cfg.DatabaseQueryTimeout, err = requireDuration("DATABASE_QUERY_TIMEOUT")
	if err != nil {
		return Config{}, err
	}

	cfg.HTTP.ReadTimeout, err = requireDuration("HTTP_READ_TIMEOUT")
	if err != nil {
		return Config{}, err
	}

	cfg.HTTP.ReadHeaderTimeout, err = requireDuration("HTTP_READ_HEADER_TIMEOUT")
	if err != nil {
		return Config{}, err
	}

	cfg.HTTP.WriteTimeout, err = requireDuration("HTTP_WRITE_TIMEOUT")
	if err != nil {
		return Config{}, err
	}

	cfg.HTTP.IdleTimeout, err = requireDuration("HTTP_IDLE_TIMEOUT")
	if err != nil {
		return Config{}, err
	}

	cfg.Positions.CheckInterval, err = requireDuration("POSITION_CHECK_INTERVAL")
	if err != nil {
		return Config{}, err
	}

	cfg.Positions.StaleAfter, err = requireDuration("POSITION_STALE_AFTER")
	if err != nil {
		return Config{}, err
	}

	cfg.Positions.Workers, err = requirePositiveInt("POSITION_WORKERS")
	if err != nil {
		return Config{}, err
	}

	cfg.Positions.QueueSize, err = requirePositiveInt("POSITION_QUEUE_SIZE")
	if err != nil {
		return Config{}, err
	}

	cfg.Positions.ScanBatchSize, err = requirePositiveInt("POSITION_SCAN_BATCH_SIZE")
	if err != nil {
		return Config{}, err
	}

	if err = loadMessaging(&cfg); err != nil {
		return Config{}, err
	}

	cfg.Push.RequestTimeout, err = requireDuration("PUSH_REQUEST_TIMEOUT")
	if err != nil {
		return Config{}, err
	}

	if err := loadLab5(&cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func loadMessaging(cfg *Config) error {
	var brokers string
	for _, entry := range []struct {
		key   string
		value *string
	}{
		{"GRPC_ADDR", &cfg.GRPCAddr},
		{"PUSH_GRPC_ADDR", &cfg.Push.GRPCAddr},
		{"BROKER_BROKERS", &brokers},
		{"TRIP_EVENTS_TOPIC", &cfg.Broker.EventsTopic},
		{"TRIP_COMMANDS_TOPIC", &cfg.Broker.CommandsTopic},
		{"TRIP_COMMANDS_DLQ_TOPIC", &cfg.Broker.DLQTopic},
		{"CONSUMER_GROUP", &cfg.Broker.Group},
	} {
		value, err := requireString(entry.key)
		if err != nil {
			return err
		}
		*entry.value = value
	}
	for broker := range strings.SplitSeq(brokers, ",") {
		if strings.TrimSpace(broker) == "" {
			return fmt.Errorf("BROKER_BROKERS contains an empty address")
		}
		cfg.Broker.Brokers = append(cfg.Broker.Brokers, strings.TrimSpace(broker))
	}
	var err error
	cfg.Broker.RequestTimeout, err = requireDuration("BROKER_REQUEST_TIMEOUT")
	if err != nil {
		return err
	}
	cfg.Broker.CommandTimeout, err = requireDuration("TRIP_COMMAND_TIMEOUT")
	if err != nil {
		return err
	}

	return nil
}

func requireString(key string) (string, error) {
	v := os.Getenv(key)
	if v == "" {
		return "", fmt.Errorf("%s is required", key)
	}
	return v, nil
}

func requireInt32(key string) (int32, error) {
	v, err := requireString(key)
	if err != nil {
		return 0, err
	}

	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}

	return int32(n), nil
}

func requirePositiveInt(key string) (int, error) {
	v, err := requireString(key)
	if err != nil {
		return 0, err
	}

	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	if n <= 0 {
		return 0, fmt.Errorf("%s must be greater than zero", key)
	}

	return n, nil
}

func requireDuration(key string) (time.Duration, error) {
	v, err := requireString(key)
	if err != nil {
		return 0, err
	}

	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, fmt.Errorf("%s must be a valid duration: %w", key, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s must be greater than zero", key)
	}

	return d, nil
}
