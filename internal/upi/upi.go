// Package upi decodes and encodes UPI and mess QR code images.
package upi

import (
	"bytes"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strings"
	"unicode"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	"rsc.io/qr"

	"messwa/internal/config"
)

// MaxQR is the largest QR image accepted (5 MB).
const MaxQR = 5 << 20

// MaxPayloadBytes is the largest QR token payload accepted for friend meals.
const MaxPayloadBytes = 2048

// ValidateImage checks that data is a PNG or JPEG within size and pixel bounds.
func ValidateImage(data []byte) error {
	if len(data) == 0 {
		return errors.New("QR image is empty")
	}
	if len(data) > MaxQR {
		return errors.New("the QR image is over 5 MB")
	}
	c, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") {
		return errors.New("the QR must be a PNG or JPEG image")
	}
	if c.Width <= 0 || c.Height <= 0 || c.Width > 8192 || c.Height > 8192 {
		return errors.New("the image is too big; crop it to the QR")
	}
	return nil
}

// DecodeQRPayload finds and decodes a QR code inside a PNG or JPEG image.
func DecodeQRPayload(data []byte) (string, error) {
	if err := ValidateImage(data); err != nil {
		return "", err
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", errors.New("couldn't read that image")
	}
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return "", errors.New("couldn't read that image")
	}
	hints := map[gozxing.DecodeHintType]any{gozxing.DecodeHintType_TRY_HARDER: true}
	res, err := qrcode.NewQRCodeReader().Decode(bmp, hints)
	if err != nil {
		return "", errors.New("no QR found in that image; try a sharper screenshot")
	}
	return res.GetText(), nil
}

// DecodeUPIQR extracts a UPI ID from a PNG or JPEG QR screenshot.
func DecodeUPIQR(data []byte) (string, error) {
	text, err := DecodeQRPayload(data)
	if err != nil {
		if strings.HasPrefix(err.Error(), "no QR found") {
			return "", errors.New("no QR found in that image; try a sharper screenshot, or type your UPI ID")
		}
		return "", err
	}
	return config.ParseUPI(text)
}

// ValidateFriendQRPayload ensures a friend's meal QR payload is a plausible
// mess token rather than an empty string, control sequence, payment URI, or URL.
func ValidateFriendQRPayload(text string) error {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return errors.New("QR payload is empty")
	}
	if len(trimmed) > MaxPayloadBytes {
		return errors.New("QR payload is too long (at most 2048 bytes)")
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return errors.New("QR payload contains invalid control characters")
		}
	}
	lower := strings.ToLower(trimmed)
	for _, bad := range []string{"upi://", "http://", "https://", "javascript:", "data:", "tel:", "mailto:"} {
		if strings.HasPrefix(lower, bad) {
			return errors.New("QR payload looks like a payment or web URL, not a mess meal QR")
		}
	}
	return nil
}

// EncodeQR encodes text into a crisp PNG QR code matching portal.Client.QR.
func EncodeQR(text string) ([]byte, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || len(trimmed) > MaxPayloadBytes {
		return nil, errors.New("QR payload must be between 1 and 2048 bytes")
	}
	code, err := qr.Encode(trimmed, qr.M)
	if err != nil {
		return nil, errors.New("QR payload could not be encoded")
	}
	code.Scale = 8
	return code.PNG(), nil
}
