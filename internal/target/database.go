// Portions of this file are derived from GoNavi's internal/db/mysql_impl.go
// and internal/db/sql_pool.go at commit 60ea586c674259d4214ad7d7e75dddfa706e577a.
// Copyright 2026 Syngnat. Licensed under Apache-2.0.
// Modified for DB Access Gateway: MySQL-only configuration, context-aware
// methods, mandatory single statements, and no SSH/desktop dependencies.
package target

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/go-sql-driver/mysql"
)

const (
	defaultSQLMaxOpenConns    = 4
	defaultSQLMaxIdleConns    = 0
	defaultSQLConnMaxLifetime = 30 * time.Minute
	defaultSQLConnMaxIdleTime = 30 * time.Second
)

type ConnectionConfig struct {
	ResourceID   string
	Version      uint64
	Host         string
	Port         uint16
	Database     string
	User         string
	Password     string
	TLSMode      string
	Location     *time.Location `json:"-"` // nil keeps the server's session time zone
	DialTimeout  time.Duration
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
}

type database interface {
	Connect(context.Context, ConnectionConfig) error
	Close() error
	Ping(context.Context) error
	SQLDB() *sql.DB
}

type MySQLDB struct {
	conn        *sql.DB
	pingTimeout time.Duration
}

func (m *MySQLDB) Connect(ctx context.Context, config ConnectionConfig) error {
	driverConfig := mysql.NewConfig()
	driverConfig.Net = "tcp"
	driverConfig.Addr = net.JoinHostPort(config.Host, fmt.Sprintf("%d", config.Port))
	driverConfig.User = config.User
	driverConfig.Passwd = config.Password
	driverConfig.DBName = config.Database
	driverConfig.MultiStatements = false
	driverConfig.InterpolateParams = false
	driverConfig.AllowAllFiles = false
	driverConfig.Timeout = config.DialTimeout
	driverConfig.ReadTimeout = config.ReadTimeout
	driverConfig.WriteTimeout = config.WriteTimeout
	if err := driverConfig.Apply(mysql.Charset("utf8mb4", "utf8mb4_unicode_ci")); err != nil {
		return errors.New("open target database failed")
	}
	driverConfig.ParseTime = true
	driverConfig.Loc = time.Local
	if config.Location != nil {
		// Location is a fixed UTC offset whose name is valid as a MySQL time_zone.
		driverConfig.Loc = config.Location
		driverConfig.Params = map[string]string{"time_zone": "'" + config.Location.String() + "'"}
	}

	switch config.TLSMode {
	case "required":
		driverConfig.TLSConfig = "true"
	case "skip_verify":
		driverConfig.TLSConfig = "skip-verify"
	case "preferred":
		driverConfig.TLSConfig = "preferred"
	case "disabled":
		driverConfig.TLSConfig = "false"
	default:
		return errors.New("unsupported TLS mode")
	}

	// A DSN round trip would reject offset locations: they are not zone names.
	connector, err := mysql.NewConnector(driverConfig)
	if err != nil {
		return errors.New("open target database failed")
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(defaultSQLMaxOpenConns)
	db.SetMaxIdleConns(defaultSQLMaxIdleConns)
	db.SetConnMaxIdleTime(defaultSQLConnMaxIdleTime)
	db.SetConnMaxLifetime(defaultSQLConnMaxLifetime)

	pingCtx, cancel := context.WithTimeout(ctx, config.DialTimeout)
	defer cancel()
	if err := db.PingContext(pingCtx); err != nil {
		_ = db.Close()
		return errors.New("target database is unavailable")
	}
	m.conn = db
	m.pingTimeout = config.DialTimeout
	return nil
}

func (m *MySQLDB) Close() error {
	if m.conn == nil {
		return nil
	}
	return m.conn.Close()
}

func (m *MySQLDB) Ping(ctx context.Context) error {
	pingCtx, cancel := context.WithTimeout(ctx, m.pingTimeout)
	defer cancel()
	return m.conn.PingContext(pingCtx)
}

func (m *MySQLDB) SQLDB() *sql.DB { return m.conn }
