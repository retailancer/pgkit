package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/retailancer/pgkit"
	"github.com/retailancer/pgkit/internal/identifier"
	"github.com/retailancer/pgkit/query"
)

type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

type Order struct {
	ID       string  `json:"id"`
	Total    float64 `json:"total"`
	Customer *User   `json:"customer"`
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	dsn := os.Getenv("PG_DSN")
	if dsn == "" {
		dsn = "postgres://postgres:postgres@localhost:54360/postgres?sslmode=disable"
	}

	fmt.Println("Connecting to PostgreSQL...")
	db, err := pgkit.New(ctx, dsn, pgkit.Options{
		MaxConns:         10,
		MinConns:         2,
		IDGenerator:      identifier.NewCUID2Generator(),
		SoftDeleteColumn: "deleted_at",
	})
	if err != nil {
		log.Printf("Could not connect to database (is it running?): %v", err)
		log.Println("Exiting example gracefully since database is offline.")
		return nil
	}
	defer db.Close()

	client := db.Client()
	defer client.Close()

	_, err = db.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS users (
			id TEXT PRIMARY KEY,
			email TEXT UNIQUE NOT NULL,
			name TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			deleted_at TIMESTAMPTZ
		);
	`)
	if err != nil {
		return fmt.Errorf("Failed to create table: %w", err)
	}
	fmt.Println("Created table 'users'.")

	_, err = db.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS orders (
			id TEXT PRIMARY KEY,
			total NUMERIC(10,2) NOT NULL,
			customer_id TEXT NOT NULL REFERENCES users(id),
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			deleted_at TIMESTAMPTZ
		);
	`)
	if err != nil {
		return fmt.Errorf("Failed to create orders table: %w", err)
	}
	fmt.Println("Created table 'orders'.")

	defer func() {
		_, _ = db.Exec(ctx, `DROP TABLE orders;`)
		_, _ = db.Exec(ctx, `DROP TABLE users;`)
		fmt.Println("Dropped tables.")
	}()

	// insert
	fmt.Println("\n--- Inserting user 'Alice' ---")
	aliceID, err := client.Insert(ctx, &query.Insert{
		Into: "users",
		Data: map[string]any{
			"email": "alice@example.com",
			"name":  "Alice Smith",
		},
	})
	if err != nil {
		return fmt.Errorf("Insert failed: %w", err)
	}
	fmt.Printf("Alice inserted successfully! Generated ID: %s\n", aliceID)

	// fetch single
	fmt.Println("\n--- Fetching user 'Alice' by ID ---")
	var user User
	err = client.One(ctx, &query.Get{
		From:      "users",
		Selection: []string{"id", "email", "name", "created_at"},
		Where: &query.Filter{
			Eq: map[string]any{"id": aliceID},
		},
	}, &user)
	if err != nil {
		return fmt.Errorf("Get user failed: %w", err)
	}
	fmt.Printf("Fetched User: %+v\n", user)

	// atomic upsert
	fmt.Println("\n--- Upserting user 'Alice' (Updating Name) ---")
	_, err = client.Upsert(ctx, &query.Upsert{
		Into:       "users",
		ConflictOn: []string{"email"},
		Data: map[string]any{
			"email": "alice@example.com",
			"name":  "Alice J. Smith",
		},
	})
	if err != nil {
		return fmt.Errorf("Upsert failed: %w", err)
	}

	var updatedUser User
	err = client.One(ctx, &query.Get{
		From: "users",
		Where: &query.Filter{
			Eq: map[string]any{"email": "alice@example.com"},
		},
	}, &updatedUser)
	if err != nil {
		return fmt.Errorf("Verification query failed: %w", err)
	}
	fmt.Printf("Fetched User after Upsert: %+v\n", updatedUser)

	// conditional upsert
	fmt.Println("\n--- Conditional Upsert (Skipping update since user is banned) ---")
	err = client.Update(ctx, &query.Update{
		Table: "users",
		Data: map[string]any{
			"status": "banned",
		},
		Where: &query.Filter{
			Eq: map[string]any{"email": "alice@example.com"},
		},
	})
	if err != nil {
		return fmt.Errorf("Failed to update status to banned: %w", err)
	}

	skippedID, err := client.Upsert(ctx, &query.Upsert{
		Into:       "users",
		ConflictOn: []string{"email"},
		Data: map[string]any{
			"email":  "alice@example.com",
			"name":   "Alice Banned",
			"status": "active",
		},
		Where: &query.Filter{
			Neq: map[string]any{"status": "banned"},
		},
	})
	if err != nil {
		return fmt.Errorf("Conditional Upsert failed: %w", err)
	}
	fmt.Printf("Conditional Upsert returned ID: %q (expected empty because user is banned)\n", skippedID)

	var checkedUser User
	err = client.One(ctx, &query.Get{
		From: "users",
		Where: &query.Filter{
			Eq: map[string]any{"email": "alice@example.com"},
		},
	}, &checkedUser)
	if err != nil {
		return fmt.Errorf("Verification query failed: %w", err)
	}
	fmt.Printf("Fetched User after skipped Conditional Upsert: %+v\n", checkedUser)

	// reset Alice's status for the join example
	err = client.Update(ctx, &query.Update{
		Table: "users",
		Data:  map[string]any{"status": "active"},
		Where: &query.Filter{Eq: map[string]any{"id": aliceID}},
	})
	if err != nil {
		return fmt.Errorf("Failed to reset Alice's status: %w", err)
	}

	// insert orders for Alice
	fmt.Println("\n--- Inserting orders for Alice ---")
	order1ID, err := client.Insert(ctx, &query.Insert{
		Into: "orders",
		Data: map[string]any{
			"total":       49.99,
			"customer_id": aliceID,
		},
	})
	if err != nil {
		return fmt.Errorf("Insert order 1 failed: %w", err)
	}
	_, err = client.Insert(ctx, &query.Insert{
		Into: "orders",
		Data: map[string]any{
			"total":       129.50,
			"customer_id": aliceID,
		},
	})
	if err != nil {
		return fmt.Errorf("Insert order 2 failed: %w", err)
	}
	fmt.Printf("Inserted 2 orders for Alice (first order ID: %s)\n", order1ID)

	// join with auto-selection: omit Selection on the Join to get all user fields
	fmt.Println("\n--- Fetching order with joined customer (auto-select all user columns) ---")
	var order Order
	err = client.One(ctx, &query.Get{
		From:      "orders",
		Selection: []string{"id", "total"},
		Where:     &query.Filter{Eq: map[string]any{"id": order1ID}},
		Include: []query.Join{
			{
				From:  "users",
				Alias: "customer",
				On:    map[string]string{"customer_id": "id"},
			},
		},
	}, &order)
	if err != nil {
		return fmt.Errorf("Get order with join failed: %w", err)
	}
	fmt.Printf("Order: id=%s total=%.2f\n", order.ID, order.Total)
	if order.Customer != nil {
		fmt.Printf("Customer: id=%s name=%s email=%s status=%s\n",
			order.Customer.ID, order.Customer.Name, order.Customer.Email, order.Customer.Status)
	}

	// omit specific columns from the primary table
	fmt.Println("\n--- Fetching user with omitted columns ---")
	var partialUser User
	err = client.One(ctx, &query.Get{
		From:  "users",
		Omit:  []string{"email", "status"}, // all other columns are selected
		Where: &query.Filter{Eq: map[string]any{"id": aliceID}},
	}, &partialUser)
	if err != nil {
		return fmt.Errorf("Get user with omit failed: %w", err)
	}
	fmt.Printf("Partial User (no email/status): id=%s name=%s email=%s status=%s\n",
		partialUser.ID, partialUser.Name, partialUser.Email, partialUser.Status)

	// omit specific columns from a join
	fmt.Println("\n--- Fetching order with omitted customer columns ---")
	type OrderPartial struct {
		ID       string  `json:"id"`
		Total    float64 `json:"total"`
		Customer *User   `json:"customer"`
	}
	var partialOrder OrderPartial
	err = client.One(ctx, &query.Get{
		From:      "orders",
		Selection: []string{"id", "total"},
		Where:     &query.Filter{Eq: map[string]any{"id": order1ID}},
		Include: []query.Join{
			{
				From:  "users",
				Alias: "customer",
				Omit:  []string{"email", "status", "created_at"}, // omit sensitive/internal fields
				On:    map[string]string{"customer_id": "id"},
			},
		},
	}, &partialOrder)
	if err != nil {
		return fmt.Errorf("Get order with join omit failed: %w", err)
	}
	fmt.Printf("Order: id=%s total=%.2f\n", partialOrder.ID, partialOrder.Total)
	if partialOrder.Customer != nil {
		fmt.Printf("Customer (partial): id=%s name=%s email=%s status=%s\n",
			partialOrder.Customer.ID, partialOrder.Customer.Name, partialOrder.Customer.Email, partialOrder.Customer.Status)
	}

	// stream rows without buffering them all in memory
	fmt.Println("\n--- Streaming orders with Each ---")
	var streamed int64
	streamed, err = client.Each(ctx, &query.Get{
		From:  "orders",
		Order: map[string]string{"created_at": "ASC"},
	}, func(row map[string]any) error {
		var o Order
		if err := query.ScanRow(row, &o); err != nil {
			return err
		}
		fmt.Printf("  streamed order %s total=%.2f\n", o.ID, o.Total)
		return nil
	})
	if err != nil {
		return fmt.Errorf("Each failed: %w", err)
	}
	fmt.Printf("Streamed %d orders without buffering the full result set.\n", streamed)

	// stateful transaction
	fmt.Println("\n--- Running Stateful Transaction ---")
	err = client.WithTx(ctx, func(tx *pgkit.Tx) error {
		_, err := tx.Insert(ctx, &query.Insert{
			Into: "users",
			Data: map[string]any{
				"email": "bob@example.com",
				"name":  "Bob",
			},
		})
		return err
	})
	if err != nil {
		return fmt.Errorf("Transaction failed: %w", err)
	}
	fmt.Println("Transaction committed successfully (Bob created).")

	// upsert with optional status (created vs updated)
	fmt.Println("\n--- Upsert with pgkit.Status (insert then update) ---")
	var status1 pgkit.WriteStatus
	id1, err := client.Upsert(ctx, &query.Upsert{
		Into:       "users",
		ConflictOn: []string{"email"},
		Data: map[string]any{
			"email": "charlie@example.com",
			"name":  "Charlie",
		},
	}, pgkit.Status(&status1))
	if err != nil {
		return fmt.Errorf("Upsert (insert) failed: %w", err)
	}
	fmt.Printf("First Upsert: ID=%s Status=%+v (expected Created=true)\n", id1, status1)

	var status2 pgkit.WriteStatus
	id2, err := client.Upsert(ctx, &query.Upsert{
		Into:       "users",
		ConflictOn: []string{"email"},
		Data: map[string]any{
			"email": "charlie@example.com",
			"name":  "Charlie Updated",
		},
	}, pgkit.Status(&status2))
	if err != nil {
		return fmt.Errorf("Upsert (update) failed: %w", err)
	}
	fmt.Printf("Second Upsert: ID=%s Status=%+v (expected Created=false)\n", id2, status2)

	// update with Returning and pgkit.Returning option
	fmt.Println("\n--- Update with Returning ---")
	var updatedUsers []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	err = client.Update(ctx, &query.Update{
		Table:     "users",
		Data:      map[string]any{"name": "Charlie Final"},
		Where:     &query.Filter{Eq: map[string]any{"email": "charlie@example.com"}},
		Returning: []string{"id", "name"},
	}, pgkit.Returning(&updatedUsers))
	if err != nil {
		return fmt.Errorf("Update with Returning failed: %w", err)
	}
	fmt.Printf("Updated users returned: %+v\n", updatedUsers)

	// update with RequireMatch
	fmt.Println("\n--- Update with RequireMatch ---")
	err = client.Update(ctx, &query.Update{
		Table:        "users",
		Data:         map[string]any{"name": "Ghost"},
		Where:        &query.Filter{Eq: map[string]any{"email": "nonexistent@example.com"}},
		RequireMatch: true,
	})
	if errors.Is(err, pgkit.ErrNotFound) {
		fmt.Println("Update with RequireMatch returned pgkit.ErrNotFound as expected.")
	} else if err != nil {
		return fmt.Errorf("Update with RequireMatch unexpected error: %w", err)
	}

	// get with Expressions
	fmt.Println("\n--- Fetching user with Expressions ---")
	var userView struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	}
	err = client.One(ctx, &query.Get{
		From:      "users",
		Selection: []string{"id"},
		Expressions: map[string]query.Expr{
			"label": "COALESCE(name, 'Anonymous') || ' <' || email || '>'",
		},
		Where: &query.Filter{Eq: map[string]any{"email": "charlie@example.com"}},
	}, &userView)
	if err != nil {
		return fmt.Errorf("Get with Expressions failed: %w", err)
	}
	fmt.Printf("User expression view: %+v\n", userView)

	return nil
}
