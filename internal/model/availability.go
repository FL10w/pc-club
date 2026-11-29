package model

import "time"

// AvailablePlace is a read-only projection of a place, its zone and computer.
type AvailablePlace struct {
	PlaceID     int64  `json:"place_id"`
	ZoneID      int64  `json:"zone_id"`
	ZoneName    string `json:"zone_name"`
	PlaceNumber int    `json:"place_number"`
	DeviceID    int64  `json:"device_id"`
	CPU         string `json:"cpu"`
	GPU         string `json:"gpu"`
	RamGB       int16  `json:"ram_gb"`
}

type AvailabilityResult struct {
	StartsAt time.Time        `json:"starts_at"`
	EndsAt   time.Time        `json:"ends_at"`
	Places   []AvailablePlace `json:"places"`
}
