package ocr

import (
	"context"
	"time"
)

// Extraction is one immutable reading of a card by one engine. A re-run adds a
// new Extraction; nothing updates an existing one. ID and CreatedAt are set by
// the store when the row is written.
type Extraction struct {
	ID              string             `json:"id"`
	Engine          string             `json:"engine"`
	Model           string             `json:"model"`
	Fields          Fields             `json:"fields"`
	FieldConfidence map[string]float64 `json:"fieldConfidence"`
	Overall         float64            `json:"overall"`
	DurationMs      int64              `json:"durationMs"`
	CreatedAt       time.Time          `json:"createdAt"`
}

// Extractor requires an authenticated upload or retry. The Chat Completions
// client forwards the caller's bearer. Responses uses only the application key.
type Extractor interface {
	Name() string
	Extract(ctx context.Context, image []byte, contentType, authorization string) (Extraction, error)
}

// Engine names.
const (
	EngineGatewayVision = "gateway-vision"
)
