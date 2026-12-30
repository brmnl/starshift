//go:build integration

package switchtest

import (
	"bufio"
	"crypto/sha1" //nolint:gosec // The opening handshake of RFC 6455 prescribes SHA-1.
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// The harness holds WebSocket connections open and watches how they end.
// It needs the opening handshake and the framing of RFC 6455 and nothing
// else of the protocol, so both are written here and no library is used.

const (
	// handshakeGUID is the fixed text of the opening handshake.
	handshakeGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

	opcodeClose = 0x8
	opcodePing  = 0x9
	opcodePong  = 0xA

	// maxPayload bounds the payload of a frame that the harness reads.
	maxPayload = 1 << 16
)

// acceptKey returns the value of the header Sec-WebSocket-Accept for a key.
func acceptKey(key string) string {
	sum := sha1.Sum([]byte(key + handshakeGUID)) //nolint:gosec // Prescribed by RFC 6455; not used for security.
	return base64.StdEncoding.EncodeToString(sum[:])
}

// readFrame reads one frame and returns its opcode and its payload.
func readFrame(r *bufio.Reader) (byte, []byte, error) {
	var header [2]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	length := uint64(header[1] & 0x7f)
	switch length {
	case 126:
		var extended [2]byte
		if _, err := io.ReadFull(r, extended[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(extended[:]))
	case 127:
		var extended [8]byte
		if _, err := io.ReadFull(r, extended[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(extended[:])
	}
	if length > maxPayload {
		return 0, nil, fmt.Errorf("frame of %d bytes", length)
	}
	var mask [4]byte
	masked := header[1]&0x80 != 0
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return header[0] & 0x0f, payload, nil
}

// writeFrame writes one final frame with a payload of less than 126 bytes.
// A client masks its frames; the harness uses the mask of zeros, which
// leaves the payload as it is.
func writeFrame(w io.Writer, opcode byte, payload []byte, masked bool) error {
	if len(payload) > 125 {
		return errors.New("payload too long for the harness")
	}
	frame := []byte{0x80 | opcode, byte(len(payload))} //nolint:gosec // The length was checked: it is at most 125.
	if masked {
		frame[1] |= 0x80
		frame = append(frame, 0, 0, 0, 0)
	}
	_, err := w.Write(append(frame, payload...))
	return err
}

// socket serves a WebSocket connection: it answers a ping, answers a close
// frame with a close frame, and ends with the connection.
func (a *app) socket(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get("Sec-WebSocket-Key")
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || key == "" {
		http.Error(w, "not a WebSocket handshake", http.StatusBadRequest)
		return
	}
	conn, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The connection ends with the handler. An error of the close has no
	// one to report to.
	defer func() { _ = conn.Close() }()
	response := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + acceptKey(key) + "\r\n" + headerRelease + ": " + a.release + "\r\n\r\n"
	if _, err := buffered.WriteString(response); err != nil {
		return
	}
	if err := buffered.Flush(); err != nil {
		return
	}
	for {
		opcode, payload, err := readFrame(buffered.Reader)
		if err != nil {
			return
		}
		switch opcode {
		case opcodeClose:
			// The peer may have closed the connection already.
			_ = writeFrame(conn, opcodeClose, payload, false)
			return
		case opcodePing:
			if err := writeFrame(conn, opcodePong, payload, false); err != nil {
				return
			}
		}
	}
}
