// Command pgschema builds the database crew-control's Postgres tests run
// against, from the migrations as the platform repo ships them.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"go.yaml.in/yaml/v3"
)

type migration struct {
	version   int
	name, sql string
	source    string
}

var migrationName = regexp.MustCompile(`^V([0-9]+)__\w+\.sql$`)

func parseName(name string) (int, error) {
	m := migrationName.FindStringSubmatch(name)
	if m == nil {
		return 0, fmt.Errorf("%s is not named V<number>__<name>.sql", name)
	}
	return strconv.Atoi(m[1])
}

func byVersion(ms []migration) (map[int]migration, error) {
	out := map[int]migration{}
	for _, m := range ms {
		if prior, ok := out[m.version]; ok {
			return nil, fmt.Errorf("V%d is defined twice: %s and %s", m.version, prior.source, m.source)
		}
		out[m.version] = m
	}
	return out, nil
}

func fromConfigMap(raw []byte, source string) ([]migration, error) {
	var cm struct {
		Data map[string]string `yaml:"data"`
	}
	if err := yaml.Unmarshal(raw, &cm); err != nil {
		return nil, fmt.Errorf("%s: %w", source, err)
	}
	if len(cm.Data) == 0 {
		return nil, fmt.Errorf("%s holds no migrations", source)
	}
	var out []migration
	for name, sql := range cm.Data {
		v, err := parseName(name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", source, err)
		}
		out = append(out, migration{version: v, name: name, sql: sql, source: source + " entry " + name})
	}
	return out, nil
}

func fromDir(dir string) ([]migration, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil {
		return nil, err
	}
	var out []migration
	for _, p := range paths {
		v, err := parseName(filepath.Base(p))
		if err != nil {
			return nil, err
		}
		sql, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		out = append(out, migration{version: v, name: filepath.Base(p), sql: string(sql), source: p})
	}
	return out, nil
}

// merge is the shipped migrations plus the local ones not shipped yet, in
// version order. A version both have must be the same migration.
func merge(shipped, local []migration) ([]migration, error) {
	all, err := byVersion(shipped)
	if err != nil {
		return nil, err
	}
	mine, err := byVersion(local)
	if err != nil {
		return nil, err
	}
	var bad []error
	for v, l := range mine {
		s, ok := all[v]
		if !ok {
			all[v] = l
			continue
		}
		if s.name != l.name || strings.TrimRight(s.sql, "\n") != strings.TrimRight(l.sql, "\n") {
			bad = append(bad, fmt.Errorf("V%d differs between %s and %s. Fix the local file to match what the platform ships; "+
				"a shipped migration is never edited, so a change needs a new version", v, s.source, l.source))
		}
	}
	if len(bad) > 0 {
		return nil, errors.Join(bad...)
	}
	out := make([]migration, 0, len(all))
	for _, m := range all {
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b migration) int { return a.version - b.version })
	return out, nil
}

// apply runs each migration in its own transaction, as the platform's job
// does. The app role is the one the shipped grants name.
func apply(ctx context.Context, dsn string, ms []migration) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `CREATE ROLE app`); err != nil {
		return fmt.Errorf("create the app role: %w", err)
	}
	for _, m := range ms {
		// With no arguments the whole file is one implicit transaction.
		if _, err := conn.Exec(ctx, m.sql); err != nil {
			return fmt.Errorf("%s: %w", m.source, err)
		}
		log.Printf("applied %s from %s", m.name, m.source)
	}
	return nil
}

func run() error {
	configMap := flag.String("configmap", "", "the platform repo's migrations ConfigMap file")
	source := flag.String("source", "", "where that file came from, for messages")
	local := flag.String("local", "minecraft/crew-control/migrations", "this repo's migrations")
	flag.Parse()
	dsn := os.Getenv("CREW_PG_TEST_DSN")
	if *configMap == "" || *source == "" || dsn == "" {
		return errors.New("-configmap, -source and CREW_PG_TEST_DSN are required")
	}
	raw, err := os.ReadFile(*configMap)
	if err != nil {
		return err
	}
	shipped, err := fromConfigMap(raw, *source)
	if err != nil {
		return err
	}
	mine, err := fromDir(*local)
	if err != nil {
		return err
	}
	all, err := merge(shipped, mine)
	if err != nil {
		return err
	}
	return apply(context.Background(), dsn, all)
}

func main() {
	log.SetFlags(0)
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
