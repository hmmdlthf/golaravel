package main

import (
	"fmt"
	"os"

	// Drivers for the native `artisan migrate*` commands.
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/mattn/go-sqlite3"

	"github.com/golaravel/golaravel/pkg/artisan"
)

func main() {
	registry := artisan.NewRegistry()
	if err := registry.Execute(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "\033[31mError:\033[0m %v\n", err)
		os.Exit(1)
	}
}
