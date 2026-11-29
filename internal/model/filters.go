package model

import "time"

type AvailabilityFilter struct {
	StartsAt, EndsAt time.Time
	ZoneID           *int64
	Limit, Offset    int
}

type DeviceFilter struct {
	Limit, Offset int
	PlaceID       *int64
	Status        *string
}

type DiscountFilter struct {
	Limit, Offset int
	ZoneID        *int64
	IsActive      *bool
	DiscountType  *string
}

type PlaceFilter struct {
	Limit, Offset int
	ZoneID        *int64
	Status        *string
}

type ProductFilter struct {
	Limit, Offset int
	Category      *string
	IsActive      *bool
}

type ReportFilter struct {
	From, To      time.Time
	Limit, Offset int
}

type ReservationFilter struct {
	Limit, Offset   int
	UserID, PlaceID *int64
	Status          *string
}

type SessionFilter struct {
	Limit, Offset                            int
	UserID, PlaceID, TariffID, ReservationID *int64
	Status                                   *string
}

type TariffFilter struct {
	Limit, Offset int
	ZoneID        *int64
	IsActive      *bool
}

type UserFilter struct {
	Limit, Offset int
	Status        *string
	Search        *string
}

type ZoneFilter struct {
	Limit, Offset int
	IsActive      *bool
}
