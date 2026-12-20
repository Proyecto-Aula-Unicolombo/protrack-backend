package entities

import (
	"time"

	"github.com/twpayne/go-geom"
)

type Track struct {
	ID          uint
	Timestamp   time.Time
	RecordedAt  time.Time
	Location    *geom.Point
	AccuracyM   *float64
	SpeedKmh    *float64
	Heading     *float64
	IsSimulated bool
	OrderID     uint
	Order       *Order
}
