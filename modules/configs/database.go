package configs

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/joho/godotenv/autoload"
	_ "github.com/lib/pq"
	"github.com/spf13/cast"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"go-api/helpers/activitylog"
	"go-api/pkg"
)

type databaseUtil struct {
	db *gorm.DB
}

var databaseInstance *databaseUtil
var databaseOnce pkg.Once

const MySQLType = "MYSQL"
const PostgresType = "POSTGRES"

type DatabaseConfig struct {
	Type   string `json:"type"`
	Suffix string `json:"suffix"`

	Username       string `json:"username"`
	Password       string `json:"password"`
	DatabaseType   string `json:"database_type"`
	DatabaseHost   string `json:"database_host"`
	DatabasePort   string `json:"database_port"`
	DatabaseName   string `json:"database_name"`
	DatabaseConfig string `json:"database_config"`
}

// DatabaseBase returns a DatabaseConfig populated from env vars.
// An optional suffix differentiates multiple connections of the same type
// (e.g. "PRIMARY", "REPLICA"). Env var keys become TYPE_SUFFIX (e.g. USERNAME_DB_MYSQL_PRIMARY).
func DatabaseBase(databaseType string, suffix ...string) *DatabaseConfig {
	if !checkType(databaseType) {
		panic(fmt.Sprintf("database type [%s] not recognized, need configuration for that type", databaseType))
	}

	sfx := ""
	if len(suffix) > 0 && suffix[0] != "" {
		sfx = "_" + suffix[0]
	}

	envKey := databaseType + sfx

	databaseConfig := DatabaseConfig{
		Type:           databaseType,
		Suffix:         sfx,
		Username:       os.Getenv(fmt.Sprintf("USERNAME_DB_%s", envKey)),
		Password:       os.Getenv(fmt.Sprintf("PASSWORD_DB_%s", envKey)),
		DatabaseType:   os.Getenv(fmt.Sprintf("DATABASE_TYPE_%s", envKey)),
		DatabaseHost:   os.Getenv(fmt.Sprintf("DATABASE_HOST_%s", envKey)),
		DatabasePort:   os.Getenv(fmt.Sprintf("DATABASE_PORT_%s", envKey)),
		DatabaseName:   os.Getenv(fmt.Sprintf("DATABASE_NAME_%s", envKey)),
		DatabaseConfig: os.Getenv(fmt.Sprintf("DATABASE_CONFIG_%s", envKey)),
	}

	return &databaseConfig
}

func checkType(databaseType string) bool {
	switch databaseType {
	case MySQLType, PostgresType:
		return true
	default:
		return false
	}
}

func (base *DatabaseConfig) GetConnection() string {
	var conn string
	if base.Type == MySQLType {
		conn = base.Username + ":" +
			base.Password + "@tcp(" +
			base.DatabaseHost + ":" +
			base.DatabasePort + ")/" +
			base.DatabaseName + "?" +
			base.DatabaseConfig
	} else if base.Type == PostgresType {
		conn = "host=" + base.DatabaseHost +
			" user=" + base.Username +
			" password=" + base.Password +
			" dbname=" + base.DatabaseName +
			" port=" + base.DatabasePort +
			" " + base.DatabaseConfig
	}

	return conn
}

func (base *DatabaseConfig) getLogger() logger.Interface {
	isDebug, _ := strconv.ParseBool(os.Getenv("DATABASE_DEBUG"))
	if !isDebug {
		return logger.Default
	}

	newLogger := logger.New(
		log.New(os.Stdout, "\r\n", log.LstdFlags), // io writer
		logger.Config{
			SlowThreshold:             time.Second, // Slow SQL threshold
			LogLevel:                  logger.Warn, // Log level
			IgnoreRecordNotFoundError: false,       // Ignore ErrRecordNotFound error for logger
			Colorful:                  true,        // Disable color
		},
	)

	return newLogger
}

func (base *DatabaseConfig) SetConnection() (*gorm.DB, error) {
	conn := base.GetConnection()
	gormConfig := &gorm.Config{
		NamingStrategy: schema.NamingStrategy{
			SingularTable: true,
		},
		Logger: base.getLogger(),
	}

	var db *gorm.DB
	var err error
	switch base.Type {
	case MySQLType:
		db, err = gorm.Open(mysql.New(mysql.Config{
			DSN: conn,
		}), gormConfig)
	case PostgresType:
		db, err = gorm.Open(postgres.New(postgres.Config{
			DSN:                  conn,
			PreferSimpleProtocol: true,
		}), gormConfig)
	default:
		return nil, fmt.Errorf("database type [%s] not recognized, need configuration for that type", base.Type)
	}

	if err != nil {
		return nil, err
	}

	err = activitylog.RegisterCallbacks(db)
	if err != nil {
		return nil, fmt.Errorf("failed to register activity log callbacks: %v", err)
	}

	// Read (SELECT) logging is opt-in: nothing is registered unless enabled.
	if cast.ToBool(os.Getenv("ACTIVITY_LOG_READ_ENABLED")) {
		err = activitylog.RegisterReadCallbacks(db, activitylog.ReadLogConfig{
			ExcludeTables: strings.Split(os.Getenv("ACTIVITY_LOG_READ_EXCLUDE_TABLES"), ","),
		})
		if err != nil {
			return nil, fmt.Errorf("failed to register activity log read callbacks: %v", err)
		}
	}

	return db, nil
}

func (base *DatabaseConfig) GetMysqlConnection(isSingleton bool) *gorm.DB {
	defer func() {
		if r := recover(); r != nil {
			fmt.Println("Recovered from panic setup database, ", r)
		}
	}()

	mysqlConn := func() *gorm.DB {
		log.Println("Initialize MYSQL database connection...")

		db, err := base.SetConnection()
		if err != nil {
			panic(err)
		}

		envKey := base.Type + base.Suffix
		maxLifetime := cast.ToInt64(os.Getenv(fmt.Sprintf("DATABASE_MAX_CONNECTION_LIFETIME_%s", envKey)))
		maxIdleConn := cast.ToInt64(os.Getenv(fmt.Sprintf("DATABASE_MAX_IDLE_CONNECTION_%s", envKey)))
		maxOpenConn := cast.ToInt64(os.Getenv(fmt.Sprintf("DATABASE_MAX_OPEN_CONNECTION_%s", envKey)))

		sqlDB, err := db.DB()
		if err != nil {
			panic(err)
		}

		sqlDB.SetConnMaxLifetime(time.Second * time.Duration(maxLifetime)) // sets the maximum amount of time a connection may be reused.
		sqlDB.SetMaxIdleConns(int(maxIdleConn))                            // sets the maximum number of connections in the idle
		sqlDB.SetMaxOpenConns(int(maxOpenConn))                            // sets the maximum number of open connections to the database.

		log.Printf("Success Initialize MYSQL database connection")
		return db
	}

	if isSingleton {
		databaseOnce.Do(func() {
			db := mysqlConn()
			if isSingleton {
				databaseInstance = &databaseUtil{
					db: db,
				}
			}
		})

		return databaseInstance.db
	} else {
		db := mysqlConn()
		return db
	}
}

func (base *DatabaseConfig) GetPostgresConnection(isSingleton bool) *gorm.DB {
	defer func() {
		if r := recover(); r != nil {
			fmt.Println("Recovered from panic setup database, ", r)
		}
	}()

	postgresConn := func() *gorm.DB {
		log.Println("Initialize Postgres database connection...")

		db, err := base.SetConnection()
		if err != nil {
			panic(err)
		}

		envKey := base.Type + base.Suffix
		maxLifetime := cast.ToInt64(os.Getenv(fmt.Sprintf("DATABASE_MAX_CONNECTION_LIFETIME_%s", envKey)))
		maxIdleConn := cast.ToInt64(os.Getenv(fmt.Sprintf("DATABASE_MAX_IDLE_CONNECTION_%s", envKey)))
		maxOpenConn := cast.ToInt64(os.Getenv(fmt.Sprintf("DATABASE_MAX_OPEN_CONNECTION_%s", envKey)))

		sqlDB, err := db.DB()
		if err != nil {
			panic(err)
		}

		sqlDB.SetConnMaxLifetime(time.Second * time.Duration(maxLifetime)) // sets the maximum amount of time a connection may be reused.
		sqlDB.SetMaxIdleConns(int(maxIdleConn))                            // sets the maximum number of connections in the idle
		sqlDB.SetMaxOpenConns(int(maxOpenConn))                            // sets the maximum number of open connections to the database.

		log.Printf("Success Initialize Postgres database connection")
		return db
	}

	if isSingleton {
		databaseOnce.Do(func() {
			db := postgresConn()
			databaseInstance = &databaseUtil{
				db: db,
			}
		})

		return databaseInstance.db
	} else {
		db := postgresConn()
		return db
	}
}
