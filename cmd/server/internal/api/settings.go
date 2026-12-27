package api

import (
	"github.com/appthrust/appserver-go/appserver/httpx"
	"github.com/appthrust/contacts/cmd/server/internal/ocr"
	"github.com/appthrust/contacts/cmd/server/internal/registration"
)

// Connection material is not evidence of an active grant. The Gateway checks
// the current grant and Bedrock configuration on each actual dispatch.
func (a *API) readingAvailable(s *request) (bool, error) {
	if !a.options.OCR.Available || a.options.OCR.Extractor != ocr.EngineJapanHaikuVision {
		return a.options.OCR.Available, nil
	}
	settings, err := s.tx.Settings()
	return err == nil && settings.Mode != registration.ModeOff, err
}

func (a *API) settings(s *request) (any, int, error) {
	settings, err := s.tx.Settings()
	return registration.ForEngine(settings, a.options.OCR.Extractor), 200, err
}

func (a *API) putSettings(s *request) (any, int, error) {
	if err := requireAdmin(s); err != nil {
		return nil, 0, err
	}
	var settings registration.Settings
	if err := decode(s, &settings); err != nil {
		return nil, 0, err
	}
	if engine := a.options.OCR.Extractor; ocr.VisionModel(engine) != "" && (settings.OCRModel != "" || len(settings.ExtractorPreference) != 1 || settings.ExtractorPreference[0] != engine) {
		return nil, 0, httpx.Invalid("This installation uses a fixed image model")
	}
	if a.options.OCR.Extractor == ocr.EngineJapanHaikuVision && settings.Mode == registration.ModeAuto {
		return nil, 0, httpx.Invalid("Japan Haiku requires member review before registration")
	}
	if err := registration.Validate(settings); err != nil {
		return nil, 0, httpx.Invalid(err.Error())
	}
	if err := s.tx.PutSettings(settings, s.viewer); err != nil {
		return nil, 0, err
	}
	// Publish runtime preferences only after the settings transaction commits.
	s.settings = &settings
	return settings, 200, nil
}
