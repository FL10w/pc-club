package model

import (
	"database/sql"
	"time"
)

// User represents the users table.
type User struct {
	UserID       int64        `json:"user_id"`
	Username     string       `json:"username"`
	Email        string       `json:"email"`
	PasswordHash string       `json:"-"`
	Balance      float64      `json:"balance"`
	Status       string       `json:"status"`
	CreatedAt    time.Time    `json:"created_at"`
	UpdatedAt    sql.NullTime `json:"updated_at"`
}

// Zone represents the zones table.
type Zone struct {
	ZoneID      int64          `json:"zone_id"`
	Name        string         `json:"name"`
	Description sql.NullString `json:"description"`
	IsActive    bool           `json:"is_active"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   sql.NullTime   `json:"updated_at"`
}

// Place represents the places table.
type Place struct {
	PlaceID     int64        `json:"place_id"`
	ZoneID      int64        `json:"zone_id"`
	PlaceNumber int          `json:"place_number"`
	Status      string       `json:"status"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   sql.NullTime `json:"updated_at"`
}

// Device represents the devices table.
type Device struct {
	DeviceID        int64          `json:"device_id"`
	PlaceID         int64          `json:"place_id"`
	InventoryCode   sql.NullString `json:"inventory_code"`
	CPU             string         `json:"cpu"`
	GPU             string         `json:"gpu"`
	RamGB           int16          `json:"ram_gb"`
	StorageGB       sql.NullInt64  `json:"storage_gb"`
	OperatingSystem sql.NullString `json:"operating_system"`
	Status          string         `json:"status"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       sql.NullTime   `json:"updated_at"`
}

// Tariff represents the tariffs table.
type Tariff struct {
	TariffID        int64        `json:"tariff_id"`
	ZoneID          int64        `json:"zone_id"`
	Name            string       `json:"name"`
	DurationMinutes int          `json:"duration_minutes"`
	Price           float64      `json:"price"`
	IsActive        bool         `json:"is_active"`
	CreatedAt       time.Time    `json:"created_at"`
	UpdatedAt       sql.NullTime `json:"updated_at"`
}

// Discount represents the discounts table.
type Discount struct {
	DiscountID         int64           `json:"discount_id"`
	ZoneID             sql.NullInt64   `json:"zone_id"`
	Name               string          `json:"name"`
	Code               string          `json:"code"`
	DiscountType       string          `json:"discount_type"`
	Value              float64         `json:"value"`
	MaxDiscountAmount  sql.NullFloat64 `json:"max_discount_amount"`
	MinDurationMinutes sql.NullInt64   `json:"min_duration_minutes"`
	ValidFrom          time.Time       `json:"valid_from"`
	ValidTo            sql.NullTime    `json:"valid_to"`
	IsActive           bool            `json:"is_active"`
	CreatedAt          time.Time       `json:"created_at"`
	UpdatedAt          sql.NullTime    `json:"updated_at"`
}

// Reservation represents the reservations table.
type Reservation struct {
	ReservationID int64          `json:"reservation_id"`
	UserID        int64          `json:"user_id"`
	PlaceID       int64          `json:"place_id"`
	StartsAt      time.Time      `json:"starts_at"`
	EndsAt        time.Time      `json:"ends_at"`
	Status        string         `json:"status"`
	Note          sql.NullString `json:"note"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     sql.NullTime   `json:"updated_at"`
}

// Session represents the sessions table.
type Session struct {
	SessionID       int64         `json:"session_id"`
	UserID          int64         `json:"user_id"`
	PlaceID         int64         `json:"place_id"`
	TariffID        int64         `json:"tariff_id"`
	ReservationID   sql.NullInt64 `json:"reservation_id"`
	DiscountID      sql.NullInt64 `json:"discount_id"`
	DurationMinutes int           `json:"duration_minutes"`
	StartedAt       time.Time     `json:"started_at"`
	PlannedEndAt    time.Time     `json:"planned_end_at"`
	EndedAt         sql.NullTime  `json:"ended_at"`
	BasePrice       float64       `json:"base_price"`
	DiscountAmount  float64       `json:"discount_amount"`
	TotalPrice      float64       `json:"total_price"`
	Status          string        `json:"status"`
	CreatedAt       time.Time     `json:"created_at"`
	UpdatedAt       sql.NullTime  `json:"updated_at"`
}

// Product represents the products table.
type Product struct {
	ProductID     int64          `json:"product_id"`
	SKU           string         `json:"sku"`
	Name          string         `json:"name"`
	Category      string         `json:"category"`
	Description   sql.NullString `json:"description"`
	Price         float64        `json:"price"`
	StockQuantity int            `json:"stock_quantity"`
	IsActive      bool           `json:"is_active"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     sql.NullTime   `json:"updated_at"`
}

// FoodOrder represents the food_orders table.
type FoodOrder struct {
	OrderID     int64          `json:"order_id"`
	UserID      int64          `json:"user_id"`
	SessionID   sql.NullInt64  `json:"session_id"`
	Status      string         `json:"status"`
	Note        sql.NullString `json:"note"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   sql.NullTime   `json:"updated_at"`
	PaidAt      sql.NullTime   `json:"paid_at"`
	CompletedAt sql.NullTime   `json:"completed_at"`
}

// OrderItem represents the order_items table.
type OrderItem struct {
	OrderItemID int64        `json:"order_item_id"`
	OrderID     int64        `json:"order_id"`
	ProductID   int64        `json:"product_id"`
	Quantity    int          `json:"quantity"`
	UnitPrice   float64      `json:"unit_price"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   sql.NullTime `json:"updated_at"`
}

// OrderDetails combines the existing order and item models for read operations.
// TotalAmount is calculated by the service from the stored item price snapshots.
type OrderDetails struct {
	Order       FoodOrder
	Items       []OrderItem
	TotalAmount float64
}

// Payment represents the payments table.
type Payment struct {
	PaymentID         int64          `json:"payment_id"`
	UserID            int64          `json:"user_id"`
	SessionID         sql.NullInt64  `json:"session_id"`
	OrderID           sql.NullInt64  `json:"order_id"`
	Amount            float64        `json:"amount"`
	Purpose           string         `json:"purpose"`
	Method            string         `json:"method"`
	Status            string         `json:"status"`
	ExternalReference sql.NullString `json:"external_reference"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         sql.NullTime   `json:"updated_at"`
	PaidAt            sql.NullTime   `json:"paid_at"`
}

// BalanceTransaction represents the balance_transactions table.
type BalanceTransaction struct {
	TransactionID   int64         `json:"transaction_id"`
	UserID          int64         `json:"user_id"`
	PaymentID       sql.NullInt64 `json:"payment_id"`
	TransactionType string        `json:"transaction_type"`
	Amount          float64       `json:"amount"`
	BalanceAfter    float64       `json:"balance_after"`
	CreatedAt       time.Time     `json:"created_at"`
}

// AuditLog represents the audit_log table.
type AuditLog struct {
	AuditID     int64         `json:"audit_id"`
	EntityName  string        `json:"entity_name"`
	EntityID    int64         `json:"entity_id"`
	Operation   string        `json:"operation"` // 'INSERT', 'UPDATE' or 'DELETE' (schema CHECK)
	OldData     string        `json:"old_data"`  // raw JSON; empty string is written as NULL
	NewData     string        `json:"new_data"`  // raw JSON; empty string is written as NULL
	ActorUserID sql.NullInt64 `json:"actor_user_id"`
	ChangedAt   time.Time     `json:"changed_at"`
}
