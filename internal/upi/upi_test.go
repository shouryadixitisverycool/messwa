package upi

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func TestEncodeDecodeQRAndFriendValidation(t *testing.T) {
	pngData, err := EncodeQR("MESS-TOKEN-2026-11-04-XYZ")
	if err != nil {
		t.Fatalf("EncodeQR: %v", err)
	}
	got, err := DecodeQRPayload(pngData)
	if err != nil {
		t.Fatalf("DecodeQRPayload: %v", err)
	}
	if got != "MESS-TOKEN-2026-11-04-XYZ" {
		t.Fatalf("payload = %q", got)
	}
	if err := ValidateFriendQRPayload(got); err != nil {
		t.Fatalf("ValidateFriendQRPayload rejected valid payload: %v", err)
	}

	for _, bad := range []string{
		"",
		"   ",
		"upi://pay?pa=alice@upi",
		"UPI://pay?pa=alice@upi",
		"https://evil.example/phish",
		"http://evil.example",
		"javascript:alert(1)",
		"line1\x00line2",
		strings.Repeat("a", MaxPayloadBytes+1),
	} {
		if err := ValidateFriendQRPayload(bad); err == nil {
			t.Errorf("ValidateFriendQRPayload(%q) succeeded, want error", bad)
		}
	}
}

func TestDecodeUPIQR(t *testing.T) {
	upiPNG, err := EncodeQR("upi://pay?pa=alice@okicici&pn=Alice")
	if err != nil {
		t.Fatal(err)
	}
	id, err := DecodeUPIQR(upiPNG)
	if err != nil || id != "alice@okicici" {
		t.Fatalf("DecodeUPIQR = %q, %v", id, err)
	}

	// Blank image has no QR.
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.White)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeUPIQR(buf.Bytes()); err == nil {
		t.Fatal("DecodeUPIQR succeeded on blank image")
	}

	// Non-image bytes rejected.
	if err := ValidateImage([]byte("not an image")); err == nil {
		t.Fatal("ValidateImage accepted garbage")
	}
}
