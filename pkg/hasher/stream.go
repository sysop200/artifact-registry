package hasher

import (
	"crypto/md5" // #nosec G501 -- MD5 требуется для генерации legacy-метаданных Maven и APT
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"io"
)

// StreamHasher объединяет подсчет контрольных сумм в процессе стриминга данных.
type StreamHasher struct {
	sha256Hash hash.Hash
	md5Hash    hash.Hash
	writer     io.Writer
	bytesRead  int64
}

// NewStreamHasher инициализирует потоковый хэшер.
func NewStreamHasher() *StreamHasher {
	s256 := sha256.New()
	m := md5.New() // #nosec G401 -- Используется только для совместимости с индексами APT/Maven, безопасность обеспечивается SHA-256
	return &StreamHasher{
		sha256Hash: s256,
		md5Hash:    m,
		writer:     io.MultiWriter(s256, m),
	}
}

// Write реализует интерфейс io.Writer для обновления хэш-сумм и счетчика байт.
func (h *StreamHasher) Write(p []byte) (n int, err error) {
	n, err = h.writer.Write(p)
	h.bytesRead += int64(n)
	return n, err
}

// SHA256 возвращает hex-представление вычисленного SHA-256.
func (h *StreamHasher) SHA256() string {
	return hex.EncodeToString(h.sha256Hash.Sum(nil))
}

// MD5 возвращает hex-представление вычисленного MD5.
func (h *StreamHasher) MD5() string {
	return hex.EncodeToString(h.md5Hash.Sum(nil))
}

// BytesRead возвращает суммарный объем обработанных байт.
func (h *StreamHasher) BytesRead() int64 {
	return h.bytesRead
}
