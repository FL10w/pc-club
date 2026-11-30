package main

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"myproject/internal/importer"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: import-products PRODUCTS.csv")
	}
	source, err := os.Open(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	defer source.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	ids, err := importer.Products(ctx, db, source)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("imported %d products", len(ids))
}
