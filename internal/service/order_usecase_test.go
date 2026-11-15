package service

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"

	"myproject/internal/database"
	"myproject/internal/model"
	"myproject/internal/repository"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestOrderTotalUsesStoredPricesAndExactCents(t *testing.T) {
	for _, tc := range []struct {
		name  string
		items []model.OrderItem
		want  float64
		err   error
	}{
		{"multiple products", []model.OrderItem{{Quantity: 3, UnitPrice: 0.29}, {Quantity: 13, UnitPrice: 0.01}}, 1, nil},
		{"free products", []model.OrderItem{{Quantity: 2147483647, UnitPrice: 0}}, 0, nil},
		{"maximum total", []model.OrderItem{{Quantity: 1, UnitPrice: 9999999999.99}}, 9999999999.99, nil},
		{"sum above maximum", []model.OrderItem{{Quantity: 1, UnitPrice: 9999999999.99}, {Quantity: 1, UnitPrice: 0.01}}, 0, ErrOrderTotalLimit},
		{"multiplication overflow guarded", []model.OrderItem{{Quantity: 2147483647, UnitPrice: 9999999999.99}}, 0, ErrOrderTotalLimit},
		{"zero quantity", []model.OrderItem{{Quantity: 0, UnitPrice: 1}}, 0, ErrInvalidOrderInput},
		{"negative price", []model.OrderItem{{Quantity: 1, UnitPrice: -1}}, 0, ErrInvalidOrderInput},
		{"nonfinite price", []model.OrderItem{{Quantity: 1, UnitPrice: math.NaN()}}, 0, ErrInvalidOrderInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := orderTotal(tc.items)
			if !errors.Is(err, tc.err) || got != tc.want {
				t.Fatalf("total=%v error=%v, want %v/%v", got, err, tc.want, tc.err)
			}
		})
	}
}

type orderPriceRepo struct {
	repository.MoneyRepository
	products map[int64]model.Product
	ids      []int64
	err      error
}

func (r *orderPriceRepo) GetProductByIDForShare(_ context.Context, _ database.DB, id int64) (*model.Product, error) {
	r.ids = append(r.ids, id)
	if r.err != nil {
		return nil, r.err
	}
	product, exists := r.products[id]
	if !exists {
		return nil, pgx.ErrNoRows
	}
	return &product, nil
}

func TestOrderPreparationKeepsExistingPriceSnapshotsAndLocksInStableOrder(t *testing.T) {
	repo := &orderPriceRepo{products: map[int64]model.Product{
		2: {ProductID: 2, Price: 0.29, StockQuantity: 10, IsActive: true},
		9: {ProductID: 9, Price: 999, StockQuantity: 10, IsActive: true},
	}}
	service := &orderService{moneyRepo: repo}
	previous := []model.OrderItem{{OrderItemID: 77, OrderID: 1, ProductID: 9, Quantity: 1, UnitPrice: 1.29}}
	items, total, err := service.prepareOrderItems(context.Background(), nil,
		[]OrderLineInput{{ProductID: 9, Quantity: 3}, {ProductID: 2, Quantity: 2}}, previous)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(repo.ids, []int64{2, 9}) {
		t.Fatalf("inconsistent product lock order: %v", repo.ids)
	}
	if total != 4.45 || items[0].OrderItemID != 77 || items[0].UnitPrice != 1.29 ||
		items[0].Quantity != 3 || items[1].UnitPrice != 0.29 || items[1].OrderItemID != 0 {
		t.Fatalf("existing snapshots or new item pricing changed: total=%v items=%+v", total, items)
	}
	if previous[0].Quantity != 1 || previous[0].UnitPrice != 1.29 {
		t.Fatal("preparation mutated the previous audit snapshot")
	}
}

func TestOrderPreparationChecksAvailabilityAndPreservesStorageErrors(t *testing.T) {
	storageFailure := errors.New("product lookup unavailable")
	for _, tc := range []struct {
		name    string
		product *model.Product
		err     error
		want    error
	}{
		{"missing product", nil, nil, ErrProductNotFound},
		{"disabled product", &model.Product{Price: 1, StockQuantity: 10}, nil, ErrOrderProductInactive},
		{"insufficient stock", &model.Product{Price: 1, StockQuantity: 1, IsActive: true}, nil, ErrOrderInsufficientStock},
		{"database error", nil, storageFailure, storageFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &orderPriceRepo{products: make(map[int64]model.Product), err: tc.err}
			if tc.product != nil {
				repo.products[1] = *tc.product
			}
			_, _, err := (&orderService{moneyRepo: repo}).prepareOrderItems(context.Background(), nil,
				[]OrderLineInput{{ProductID: 1, Quantity: 2}}, nil)
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
}

func TestOrderInputRejectedBeforeDatabaseUse(t *testing.T) {
	svc := NewOrderUseCase(nil, nil, nil)
	nulNote := "bad\x00note"
	for _, tc := range []struct {
		name  string
		input CreateOrderInput
		want  error
	}{
		{"missing user ID", CreateOrderInput{}, ErrInvalidUserID},
		{"empty items", CreateOrderInput{UserID: 1}, ErrInvalidOrderInput},
		{"zero quantity", CreateOrderInput{UserID: 1, Items: []OrderLineInput{{ProductID: 1}}}, ErrInvalidOrderInput},
		{"negative quantity", CreateOrderInput{UserID: 1, Items: []OrderLineInput{{ProductID: 1, Quantity: -1}}}, ErrInvalidOrderInput},
		{"invalid product ID", CreateOrderInput{UserID: 1, Items: []OrderLineInput{{Quantity: 1}}}, ErrInvalidOrderInput},
		{"duplicate product", CreateOrderInput{UserID: 1, Items: []OrderLineInput{{ProductID: 1, Quantity: 1}, {ProductID: 1, Quantity: 2}}}, ErrInvalidOrderInput},
		{"invalid note", CreateOrderInput{UserID: 1, Items: []OrderLineInput{{ProductID: 1, Quantity: 1}}, Note: &nulNote}, ErrInvalidOrderInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.CreateOrder(context.Background(), nil, tc.input)
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
		})
	}
	if _, err := svc.UpdateOrder(context.Background(), nil, 1, UpdateOrderInput{}); !errors.Is(err, ErrInvalidOrderInput) {
		t.Fatalf("empty PATCH: %v", err)
	}
	if _, err := svc.UpdateOrder(context.Background(), nil, 1, UpdateOrderInput{Items: []OrderLineInput{}}); !errors.Is(err, ErrInvalidOrderInput) {
		t.Fatalf("empty composition: %v", err)
	}
}

func TestOrderStorageErrorTranslationIsNarrow(t *testing.T) {
	for _, tc := range []struct {
		name, code, constraint, message string
		want                            error
	}{
		{"missing user", "23503", "food_orders_user_id_fkey", "", ErrUserNotFound},
		{"missing product", "23001", "order_items_product_id_fkey", "", ErrProductNotFound},
		{"paid line guard", "23514", "", "Items of a paid/closed order cannot be changed", ErrOrderStateConflict},
		{"price guard", "23514", "", "Order item must use current price of an active product", ErrOrderProductInactive},
		{"unknown check failure", "23514", "", "injected storage failure", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failure := &pgconn.PgError{Code: tc.code, ConstraintName: tc.constraint, Message: tc.message}
			want := tc.want
			if want == nil {
				want = failure
			}
			if got := orderWriteError(failure); !errors.Is(got, want) {
				t.Fatalf("want %v, got %v", want, got)
			}
		})
	}
}
