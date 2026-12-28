import { describe, expect, it } from 'vitest'
import { detectFileViewMode, imageDownloadName, isBinaryContent, isImageExtension, isLikelyBinaryExtension, isMarkdownExtension, isSvgExtension, sniffImageMime } from '~/lib/fileType'

describe('imageDownloadName', () => {
  it('keeps only a file name that matches the image type', () => {
    expect(imageDownloadName('image/png', '/repo/img/Logo.PNG')).toBe('Logo.PNG')
    expect(imageDownloadName('image/jpeg', 'C:\\img\\photo.jpeg')).toBe('photo.jpeg')
    expect(imageDownloadName('image/png', 'payload.html')).toBe('image.png')
    expect(imageDownloadName('image/svg+xml', '')).toBe('image.svg')
    expect(imageDownloadName('image/jpeg')).toBe('image.jpg')
    expect(imageDownloadName('image/gif', 'bad\u202E.gif')).toBe('image.gif')
  })
})

describe('isImageExtension', () => {
  const imageExts = [
    'png',
    'jpg',
    'jpeg',
    'gif',
    'bmp',
    'webp',
    'svg',
    'ico',
    'avif',
  ]
  for (const ext of imageExts) {
    it(`returns true for .${ext}`, () => {
      expect(isImageExtension(`test.${ext}`)).toBe(true)
    })
    it(`returns true for .${ext.toUpperCase()} (case-insensitive)`, () => {
      expect(isImageExtension(`test.${ext.toUpperCase()}`)).toBe(true)
    })
  }

  it('returns false for text files', () => {
    expect(isImageExtension('test.txt')).toBe(false)
    expect(isImageExtension('test.ts')).toBe(false)
    expect(isImageExtension('test.json')).toBe(false)
  })

  it('returns false for files without extension', () => {
    expect(isImageExtension('Makefile')).toBe(false)
  })

  it('handles paths with directories', () => {
    expect(isImageExtension('/home/user/images/photo.png')).toBe(true)
    expect(isImageExtension('/home/user/code/main.go')).toBe(false)
  })
})

describe('sniffImageMime', () => {
  const ascii = (text: string) => new TextEncoder().encode(text)

  it('identifies PNG, JPEG, GIF87a, GIF89a, WebP, and AVIF from magic bytes regardless of extension', () => {
    const pngBytes = new Uint8Array([
      0x89,
      0x50,
      0x4E,
      0x47,
      0x0D,
      0x0A,
      0x1A,
      0x0A,
    ])
    const jpegBytes = new Uint8Array([
      0xFF,
      0xD8,
      0xFF,
      0xE0,
    ])
    expect(sniffImageMime('noext', pngBytes)).toBe('image/png')
    expect(sniffImageMime('wrong.txt', jpegBytes)).toBe('image/jpeg')
    expect(sniffImageMime('wrong.jpg', ascii('GIF87a....'))).toBe('image/gif')
    expect(sniffImageMime('wrong.jpg', ascii('GIF89a....'))).toBe('image/gif')
    expect(sniffImageMime('noext', ascii('RIFF1234WEBP'))).toBe('image/webp')
    expect(sniffImageMime('noext', ascii('\0\0\0\x18ftypavif'))).toBe('image/avif')
    expect(sniffImageMime('noext', ascii('\0\0\0\x18ftypmif1\0\0\0\0avis'))).toBe('image/avif')
  })

  it('ignores avif/avis bytes outside aligned ISO BMFF ftyp brands', () => {
    // Bytes 12..15 are minor_version, not a compatible brand.
    expect(sniffImageMime('video.mp4', ascii('\0\0\0\x18ftypisomavis\0\0\0\0isom'))).toBe('application/octet-stream')
    // Straddles a 4-byte brand boundary starting at offset 17.
    expect(sniffImageMime('video.mp4', ascii('\0\0\0\x1Cftypisom\0\0\0\0XavifXXX'))).toBe('application/octet-stream')
    // Appears in a later box past the 16-byte ftyp box size.
    expect(sniffImageMime('video.mp4', ascii('\0\0\0\x10ftypisom\0\0\0\0avif'))).toBe('application/octet-stream')
    // Box size smaller than a valid ftyp header (< 12 bytes).
    expect(sniffImageMime('video.mp4', ascii('\0\0\0\x08ftypavif'))).toBe('application/octet-stream')
  })

  it('falls back to the file extension for empty or short buffers', () => {
    expect(sniffImageMime('icon.svg', new Uint8Array(0))).toBe('image/svg+xml')
    expect(sniffImageMime('icon.svg', ascii('<svg></svg>'))).toBe('image/svg+xml')
    expect(sniffImageMime('photo.bmp', new Uint8Array([0x42, 0x4D]))).toBe('image/bmp')
    expect(sniffImageMime('favicon.ico', new Uint8Array([0x00, 0x00, 0x01, 0x00]))).toBe('image/x-icon')
    expect(sniffImageMime('unknown', new Uint8Array([0x01, 0x02]))).toBe('application/octet-stream')
    expect(sniffImageMime('unknown', ascii('RIFF1234'))).toBe('application/octet-stream')
  })
})

describe('isMarkdownExtension', () => {
  it('returns true for .md', () => {
    expect(isMarkdownExtension('README.md')).toBe(true)
  })

  it('returns true for .markdown', () => {
    expect(isMarkdownExtension('doc.markdown')).toBe(true)
  })

  it('returns true for .mdx', () => {
    expect(isMarkdownExtension('page.mdx')).toBe(true)
  })

  it('is case-insensitive', () => {
    expect(isMarkdownExtension('README.MD')).toBe(true)
  })

  it('returns false for non-markdown files', () => {
    expect(isMarkdownExtension('test.txt')).toBe(false)
    expect(isMarkdownExtension('test.ts')).toBe(false)
  })
})

describe('isSvgExtension', () => {
  it('returns true for .svg', () => {
    expect(isSvgExtension('icon.svg')).toBe(true)
  })

  it('is case-insensitive', () => {
    expect(isSvgExtension('icon.SVG')).toBe(true)
  })

  it('returns false for non-svg files', () => {
    expect(isSvgExtension('icon.png')).toBe(false)
  })
})

describe('isLikelyBinaryExtension', () => {
  it('returns true for known archive extensions', () => {
    expect(isLikelyBinaryExtension('bundle.zip')).toBe(true)
    expect(isLikelyBinaryExtension('release.tar.gz')).toBe(true)
    expect(isLikelyBinaryExtension('archive.7z')).toBe(true)
  })

  it('returns true for known executable / object extensions', () => {
    expect(isLikelyBinaryExtension('app.exe')).toBe(true)
    expect(isLikelyBinaryExtension('libfoo.so')).toBe(true)
    expect(isLikelyBinaryExtension('main.o')).toBe(true)
  })

  it('returns true for office / PDF / media / font / database / disk-image extensions', () => {
    expect(isLikelyBinaryExtension('report.pdf')).toBe(true)
    expect(isLikelyBinaryExtension('slides.pptx')).toBe(true)
    expect(isLikelyBinaryExtension('song.mp3')).toBe(true)
    expect(isLikelyBinaryExtension('movie.mkv')).toBe(true)
    expect(isLikelyBinaryExtension('font.woff2')).toBe(true)
    expect(isLikelyBinaryExtension('cache.sqlite')).toBe(true)
    expect(isLikelyBinaryExtension('boot.iso')).toBe(true)
  })

  it('is case-insensitive', () => {
    expect(isLikelyBinaryExtension('Bundle.ZIP')).toBe(true)
    expect(isLikelyBinaryExtension('Report.PDF')).toBe(true)
  })

  it('returns false for source-code extensions', () => {
    expect(isLikelyBinaryExtension('index.ts')).toBe(false)
    expect(isLikelyBinaryExtension('main.go')).toBe(false)
    expect(isLikelyBinaryExtension('app.py')).toBe(false)
    expect(isLikelyBinaryExtension('README.md')).toBe(false)
  })

  it('returns false for image extensions (handled by isImageExtension)', () => {
    expect(isLikelyBinaryExtension('photo.png')).toBe(false)
    expect(isLikelyBinaryExtension('icon.svg')).toBe(false)
  })

  it('returns false for paths without an extension', () => {
    expect(isLikelyBinaryExtension('Makefile')).toBe(false)
    expect(isLikelyBinaryExtension('Dockerfile')).toBe(false)
    expect(isLikelyBinaryExtension('/etc/hosts')).toBe(false)
  })

  it('does not treat a dot inside a parent directory as an extension', () => {
    expect(isLikelyBinaryExtension('archive.zip/inside/file')).toBe(false)
    expect(isLikelyBinaryExtension('C:\\Program Files\\app\\readme')).toBe(false)
  })
})

describe('isBinaryContent', () => {
  it('returns true for content with null bytes', () => {
    const bytes = new Uint8Array([0x48, 0x65, 0x6C, 0x00, 0x6F])
    expect(isBinaryContent(bytes)).toBe(true)
  })

  it('returns false for printable ASCII text', () => {
    const text = new TextEncoder().encode('Hello, World!\n')
    expect(isBinaryContent(text)).toBe(false)
  })

  it('returns false for UTF-8 text', () => {
    const text = new TextEncoder().encode('Hello 你好 こんにちは')
    expect(isBinaryContent(text)).toBe(false)
  })

  it('returns true for high ratio of non-printable bytes', () => {
    const bytes = new Uint8Array(100)
    for (let i = 0; i < 100; i++) {
      bytes[i] = i < 50
        ? 0x01
        : 0x41
    }
    expect(isBinaryContent(bytes)).toBe(true)
  })

  it('returns false for empty content', () => {
    expect(isBinaryContent(new Uint8Array(0))).toBe(false)
  })

  it('only checks first 512 bytes', () => {
    const bytes = new Uint8Array(1024)
    bytes.fill(0x41) // Fill with 'A'
    bytes[600] = 0x00 // Null byte after 512-byte check window
    expect(isBinaryContent(bytes)).toBe(false)
  })
})

describe('detectFileViewMode', () => {
  it('returns "image" for image extensions', () => {
    expect(detectFileViewMode('photo.png', new Uint8Array([0x89, 0x50, 0x4E, 0x47]))).toBe('image')
  })

  it('returns "markdown" for markdown extensions', () => {
    const text = new TextEncoder().encode('# Hello World')
    expect(detectFileViewMode('README.md', text)).toBe('markdown')
  })

  it('returns "text" for text content', () => {
    const text = new TextEncoder().encode('function hello() {}')
    expect(detectFileViewMode('main.ts', text)).toBe('text')
  })

  it('returns "binary" for binary content with non-image extension', () => {
    const bytes = new Uint8Array([0x00, 0x01, 0x02, 0x03])
    expect(detectFileViewMode('data.bin', bytes)).toBe('binary')
  })

  it('keeps raster and binary detection for a misleading HTML extension', () => {
    const png = Uint8Array.of(0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A)
    expect(detectFileViewMode('image.HTM', png)).toBe('image')
    expect(detectFileViewMode('binary.html', Uint8Array.of(0, 1, 2))).toBe('binary')
    expect(detectFileViewMode('report.html', new TextEncoder().encode('<p>Report</p>'))).toBe('html')
  })

  it('prioritizes image extension over binary content', () => {
    const bytes = new Uint8Array([0x89, 0x50, 0x4E, 0x47, 0x00])
    expect(detectFileViewMode('image.png', bytes)).toBe('image')
  })

  it('prioritizes markdown extension over binary check', () => {
    const text = new TextEncoder().encode('# Title\n\nSome content')
    expect(detectFileViewMode('doc.md', text)).toBe('markdown')
  })

  it('returns "image" for extensionless or misnamed raster image bytes', () => {
    const pngBytes = new Uint8Array([
      0x89,
      0x50,
      0x4E,
      0x47,
      0x0D,
      0x0A,
      0x1A,
      0x0A,
      0x00,
    ])
    expect(detectFileViewMode('noext', pngBytes)).toBe('image')
    expect(detectFileViewMode('photo.txt', pngBytes)).toBe('image')
    // Markdown files stay in markdown mode even if binary bytes appear.
    expect(detectFileViewMode('notes.md', pngBytes)).toBe('markdown')
  })
})
