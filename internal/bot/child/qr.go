package child

import qrcode "github.com/skip2/go-qrcode"

// qrSize is the side of the rendered QR image in pixels.
const qrSize = 512

// qrPNG renders content as a square PNG QR code.
func qrPNG(content string) ([]byte, error) {
	q, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return nil, err
	}
	return q.PNG(qrSize)
}
