// Command pdfinvoices: operator tasks for the hospital invoice service.
//
//	pdfinvoices migrate up            apply all SQL migrations (runs before the api starts)
//	pdfinvoices migrate down N        roll back N migrations
//	pdfinvoices migrate version       print the current version
//	pdfinvoices hash-password         read a password from stdin, print its bcrypt hash
//	                                  (for BOOTSTRAP_ADMIN_PASSWORD_HASH; plaintext never goes into env)
//	pdfinvoices verify-storage        restore check: every documents row has its file with the right sha256
package main

import (
	"bufio"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	_ "github.com/joho/godotenv/autoload"
	"github.com/spf13/cast"
	"golang.org/x/crypto/bcrypt"

	"go-api/helpers/pdfstore"
	"go-api/modules/configs"
	"go-api/modules/models"
)

func usage() {
	fmt.Fprintln(os.Stderr, "usage: pdfinvoices migrate up|down N|version | hash-password | verify-storage")
	os.Exit(2)
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "migrate":
		err = runMigrate(os.Args[2:])
	case "hash-password":
		err = hashPassword()
	case "verify-storage":
		err = verifyStorage()
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func databaseURL() string {
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(os.Getenv("USERNAME_DB_POSTGRES"), os.Getenv("PASSWORD_DB_POSTGRES")),
		Host:   os.Getenv("DATABASE_HOST_POSTGRES") + ":" + os.Getenv("DATABASE_PORT_POSTGRES"),
		Path:   "/" + os.Getenv("DATABASE_NAME_POSTGRES"),
	}
	q := url.Values{}
	sslmode := os.Getenv("DATABASE_SSLMODE_POSTGRES")
	if sslmode == "" {
		sslmode = "disable"
	}
	q.Set("sslmode", sslmode)
	q.Set("x-migrations-table", "schema_migrations")
	u.RawQuery = q.Encode()
	return u.String()
}

func runMigrate(args []string) error {
	if len(args) == 0 {
		usage()
	}
	path := os.Getenv("MIGRATIONS_PATH")
	if path == "" {
		path = "migrations"
	}
	m, err := migrate.New("file://"+path, databaseURL())
	if err != nil {
		return err
	}
	defer m.Close()

	switch args[0] {
	case "up":
		err = m.Up()
	case "down":
		if len(args) < 2 {
			return errors.New("migrate down needs a number of steps")
		}
		n, convErr := strconv.Atoi(args[1])
		if convErr != nil || n <= 0 {
			return errors.New("migrate down needs a positive number of steps")
		}
		err = m.Steps(-n)
	case "version":
		v, dirty, verr := m.Version()
		if verr != nil {
			return verr
		}
		fmt.Printf("version %d (dirty: %v)\n", v, dirty)
		return nil
	default:
		usage()
	}
	if errors.Is(err, migrate.ErrNoChange) {
		fmt.Println("migrations: no change")
		return nil
	}
	if err == nil {
		v, _, _ := m.Version()
		fmt.Printf("migrations: now at version %d\n", v)
	}
	return err
}

func hashPassword() error {
	fmt.Fprint(os.Stderr, "password: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return err
	}
	password := strings.TrimRight(line, "\r\n")
	if len([]rune(password)) < 10 {
		return errors.New("the password must be at least 10 characters")
	}
	cost := cast.ToInt(os.Getenv("PASSWORD_COST"))
	if cost < 15 {
		cost = 15
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), cost)
	if err != nil {
		return err
	}
	fmt.Println(string(hash))
	fmt.Fprintln(os.Stderr, "In docker-compose*.yml escape every $ as $$, or put the hash in an env_file.")
	return nil
}

func verifyStorage() error {
	db := configs.DatabaseBase(configs.PostgresType).GetPostgresConnection(true)
	if db == nil {
		return errors.New("database unavailable")
	}
	store := pdfstore.FromEnv()
	var docs []models.Document
	if err := db.Order("id").Find(&docs).Error; err != nil {
		return err
	}
	bad := 0
	for _, d := range docs {
		if err := store.Verify(d.StorageKey, d.Sha256); err != nil {
			bad++
			fmt.Printf("MISSING/MISMATCH document=%d invoice=%d key=%s: %v\n", d.ID, d.InvoiceID, d.StorageKey, err)
		}
	}
	fmt.Printf("checked %d documents, %d problems\n", len(docs), bad)
	if bad > 0 {
		return fmt.Errorf("%d documents failed the restore check", bad)
	}
	return nil
}
