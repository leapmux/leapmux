package browser

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/tabcreation"
)

const (
	// OfflineDocumentHostSuffix is the reserved synthetic domain suffix for
	// staged offline artifact documents served exclusively inside EgressProxy.
	OfflineDocumentHostSuffix = contracts.BrowserOfflineDocumentHostSuffix
	// OfflineDocumentCSP is the strict Content-Security-Policy emitted on every
	// offline artifact document response.
	OfflineDocumentCSP = "default-src 'self' 'unsafe-inline' data: blob:; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'none'"

	documentMetaFile  = "meta.json"
	documentBodyFile  = "index"
	documentIOReadMax = 30 * time.Second
)

type documentMeta struct {
	MediaType string `json:"media_type"`
}

// DocumentURL returns the canonical offline document URL for docID.
func DocumentURL(docID string) string {
	return "http://" + docID + OfflineDocumentHostSuffix + "/"
}

// validDocID reports whether docID is a safe single-label DNS & path identifier.
func validDocID(docID string) bool {
	if docID == "" || len(docID) > 63 || strings.Contains(docID, ".") {
		return false
	}
	if !tabcreation.ValidTabID(docID) {
		return false
	}
	for _, r := range docID {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
		default:
			return false
		}
	}
	return docID[0] != '-' && docID[len(docID)-1] != '-'
}

// parseDocumentHost inspects host and reports whether it falls under the
// reserved offline document host suffixes. When it does and the single
// subdomain label is a valid document id, docID is returned.
func parseDocumentHost(host string) (docID string, isDocHost bool) {
	norm := pinKey(host)
	for _, suffix := range contracts.BrowserOfflineDocumentReservedHostSuffixes {
		bare := strings.TrimPrefix(suffix, ".")
		if norm == bare {
			return "", true
		}
		if label, ok := strings.CutSuffix(norm, suffix); ok {
			if validDocID(label) {
				return label, true
			}
			return "", true
		}
	}
	return "", false
}

// isReservedDocumentHost reports whether host targets a reserved offline
// document host.
func isReservedDocumentHost(host string) bool {
	_, ok := parseDocumentHost(host)
	return ok
}

// StageDocument writes a staged offline document's metadata and body into dir
// (which must already exist).
func StageDocument(dir, mediaType string, data []byte) error {
	metaBytes, err := json.Marshal(documentMeta{MediaType: mediaType})
	if err != nil {
		return fmt.Errorf("encode document metadata: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, documentMetaFile), metaBytes, 0o600); err != nil {
		return fmt.Errorf("write document metadata: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, documentBodyFile), data, 0o600); err != nil {
		return fmt.Errorf("write document body: %w", err)
	}
	return nil
}

// DocumentStore serves staged HTML/SVG documents for a single offline browser
// tab from <DataDir>/browser/documents/<tab_id>/<doc_id>/ over an in-memory
// net.Pipe() without opening any host TCP port.
type DocumentStore struct {
	tabDir string
}

// NewDocumentStore returns a tab-scoped DocumentStore rooted at
// <dataDir>/browser/documents/<tabID>.
func NewDocumentStore(dataDir, tabID string) (*DocumentStore, error) {
	if dataDir == "" {
		return nil, errors.New("data directory is required for offline documents")
	}
	dir, err := TabDir(dataDir, TabDirDocuments, tabID)
	if err != nil {
		return nil, err
	}
	return &DocumentStore{tabDir: dir}, nil
}

func (s *DocumentStore) docDir(docID string) (string, error) {
	if s == nil || !validDocID(docID) {
		return "", os.ErrNotExist
	}
	return ChildDir(s.tabDir, docID)
}

func (s *DocumentStore) openDocument(docID string) (string, *os.File, int64, error) {
	dir, err := s.docDir(docID)
	if err != nil {
		return "", nil, 0, err
	}
	metaRaw, err := os.ReadFile(filepath.Join(dir, documentMetaFile)) // #nosec G304 -- docID is validated by validDocID and ChildDir
	if err != nil {
		return "", nil, 0, err
	}
	var meta documentMeta
	if err := json.Unmarshal(metaRaw, &meta); err != nil {
		return "", nil, 0, fmt.Errorf("decode document metadata: %w", err)
	}
	mediaType := strings.TrimSpace(meta.MediaType)
	if mediaType == "" {
		return "", nil, 0, errors.New("document metadata missing media_type")
	}
	bodyPath := filepath.Join(dir, documentBodyFile)
	bodyFile, err := os.Open(bodyPath) // #nosec G304 -- docID is validated by validDocID and ChildDir
	if err != nil {
		return "", nil, 0, err
	}
	info, err := bodyFile.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = bodyFile.Close()
		if err == nil {
			err = os.ErrNotExist
		}
		return "", nil, 0, err
	}
	return mediaType, bodyFile, info.Size(), nil
}

// Has reports whether docID is staged under this tab's document directory.
func (s *DocumentStore) Has(docID string) bool {
	dir, err := s.docDir(docID)
	if err != nil {
		return false
	}
	if _, err := os.Stat(filepath.Join(dir, documentMetaFile)); err != nil {
		return false
	}
	if _, err := os.Stat(filepath.Join(dir, documentBodyFile)); err != nil {
		return false
	}
	return true
}

// ServeConn opens an in-memory HTTP/1.1 connection serving the staged document
// docID. The returned net.Conn wraps paired net.Pipe() streams with a
// *net.TCPAddr LocalAddr so github.com/things-go/go-socks5@v0.1.4 SendReply
// encodes a valid IPv4 reply and CloseWrite unblocks incomplete requests.
func (s *DocumentStore) ServeConn(docID string) (net.Conn, error) {
	mediaType, bodyFile, size, err := s.openDocument(docID)
	if err != nil {
		return nil, &EgressRefusedError{Host: docID + OfflineDocumentHostSuffix, Reason: "staged document not found"}
	}
	clientConn, serverConn := newDocumentPipePair()
	go serveDocumentHTTPFile(serverConn, mediaType, bodyFile, size)
	return clientConn, nil
}

func serveDocumentHTTP(conn net.Conn, mediaType, bodyPath string) {
	serveDocumentHTTPWith(conn, mediaType, func() (io.ReadCloser, int64, error) {
		f, err := os.Open(bodyPath) // #nosec G304 -- bodyPath is validated by validDocID and ChildDir
		if err != nil {
			return nil, 0, err
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			_ = f.Close()
			if err == nil {
				err = os.ErrNotExist
			}
			return nil, 0, err
		}
		return f, info.Size(), nil
	})
}

func serveDocumentHTTPFile(conn net.Conn, mediaType string, bodyFile *os.File, size int64) {
	opened := false
	defer func() {
		if !opened {
			_ = bodyFile.Close()
		}
	}()
	serveDocumentHTTPWith(conn, mediaType, func() (io.ReadCloser, int64, error) {
		opened = true
		return bodyFile, size, nil
	})
}

func serveDocumentHTTPWith(conn net.Conn, mediaType string, openBody func() (io.ReadCloser, int64, error)) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(documentIOReadMax))
	br := bufio.NewReader(io.LimitReader(conn, 64<<10))
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	defer func() { _ = req.Body.Close() }()

	header := make(http.Header)
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", OfflineDocumentCSP)
	header.Set("Cache-Control", "no-store")
	header.Set("Connection", "close")

	resp := &http.Response{
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     header,
		Request:    req,
		Close:      true,
	}

	writeNotFound := func() {
		resp.StatusCode = http.StatusNotFound
		resp.Status = http.StatusText(http.StatusNotFound)
		header.Set("Content-Type", "text/plain; charset=utf-8")
		msg := []byte("not found\n")
		header.Set("Content-Length", strconv.Itoa(len(msg)))
		resp.ContentLength = int64(len(msg))
		if req.Method == http.MethodGet {
			resp.Body = io.NopCloser(bytes.NewReader(msg))
		}
	}

	path := req.URL.Path
	switch {
	case req.Method != http.MethodGet && req.Method != http.MethodHead:
		resp.StatusCode = http.StatusMethodNotAllowed
		resp.Status = http.StatusText(http.StatusMethodNotAllowed)
		header.Set("Allow", "GET, HEAD")
		header.Set("Content-Length", "0")
		resp.ContentLength = 0
	case path == "/" || path == "":
		body, size, openErr := openBody()
		if openErr != nil {
			writeNotFound()
			break
		}
		resp.StatusCode = http.StatusOK
		resp.Status = http.StatusText(http.StatusOK)
		header.Set("Content-Type", mediaType)
		header.Set("Content-Length", strconv.FormatInt(size, 10))
		resp.ContentLength = size
		if req.Method == http.MethodHead {
			_ = body.Close()
		} else {
			defer func() { _ = body.Close() }()
			resp.Body = io.NopCloser(io.LimitReader(body, size))
		}
	default:
		writeNotFound()
	}
	_ = resp.Write(conn)
}

var syntheticDocTCPAddr = &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 80}

// documentPipeConn pairs two independent net.Pipe halves so CloseWrite closes
// only the outgoing direction without aborting the response stream.
type documentPipeConn struct {
	reader net.Conn
	writer net.Conn
}

func newDocumentPipePair() (client, server *documentPipeConn) {
	reqClient, reqServer := net.Pipe()
	respServer, respClient := net.Pipe()
	return &documentPipeConn{reader: respClient, writer: reqClient},
		&documentPipeConn{reader: reqServer, writer: respServer}
}

func (c *documentPipeConn) Read(p []byte) (int, error)         { return c.reader.Read(p) }
func (c *documentPipeConn) Write(p []byte) (int, error)        { return c.writer.Write(p) }
func (c *documentPipeConn) CloseWrite() error                  { return c.writer.Close() }
func (c *documentPipeConn) Close() error                       { return errors.Join(c.writer.Close(), c.reader.Close()) }
func (*documentPipeConn) LocalAddr() net.Addr                  { return syntheticDocTCPAddr }
func (*documentPipeConn) RemoteAddr() net.Addr                 { return syntheticDocTCPAddr }
func (c *documentPipeConn) SetReadDeadline(t time.Time) error  { return c.reader.SetReadDeadline(t) }
func (c *documentPipeConn) SetWriteDeadline(t time.Time) error { return c.writer.SetWriteDeadline(t) }
func (c *documentPipeConn) SetDeadline(t time.Time) error {
	return errors.Join(c.reader.SetReadDeadline(t), c.writer.SetWriteDeadline(t))
}
