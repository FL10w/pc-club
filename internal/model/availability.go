package model

// AvailablePlace is a read-only projection of a place, its zone and computer.
type AvailablePlace struct {
	PlaceID     int64
	ZoneID      int64
	ZoneName    string
	PlaceNumber int
	DeviceID    int64
	CPU         string
	GPU         string
	RamGB       int16
}
