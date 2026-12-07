package quark

import (
	"bytes"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

func TestDecodeSubtitleToUTF8(t *testing.T) {
	assSample := "[Script Info]\r\nDialogue: 1,0:00:00.00,0:00:05.00,Default,,0,0,0,,中文测试字幕"

	// 1. UTF-16 LE BOM
	utf16LEBOM, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(assSample))
	if err != nil {
		t.Fatalf("encode utf16-le bom failed: %v", err)
	}
	if got := string(DecodeSubtitleToUTF8(utf16LEBOM)); got != assSample {
		t.Fatalf("UTF-16 LE BOM mismatch: got %q, want %q", got, assSample)
	}

	// 2. UTF-16 BE BOM
	utf16BEBOM, err := unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(assSample))
	if err != nil {
		t.Fatalf("encode utf16-be bom failed: %v", err)
	}
	if got := string(DecodeSubtitleToUTF8(utf16BEBOM)); got != assSample {
		t.Fatalf("UTF-16 BE BOM mismatch: got %q, want %q", got, assSample)
	}

	// 3. 无 BOM UTF-16 LE
	utf16LENoBOM, err := unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewEncoder().Bytes([]byte(assSample))
	if err != nil {
		t.Fatalf("encode utf16-le no-bom failed: %v", err)
	}
	if got := string(DecodeSubtitleToUTF8(utf16LENoBOM)); got != assSample {
		t.Fatalf("BOMless UTF-16 LE mismatch: got %q, want %q", got, assSample)
	}

	// 4. 无 BOM UTF-16 BE
	utf16BENoBOM, err := unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM).NewEncoder().Bytes([]byte(assSample))
	if err != nil {
		t.Fatalf("encode utf16-be no-bom failed: %v", err)
	}
	if got := string(DecodeSubtitleToUTF8(utf16BENoBOM)); got != assSample {
		t.Fatalf("BOMless UTF-16 BE mismatch: got %q, want %q", got, assSample)
	}

	// 5. UTF-8 BOM
	utf8BOM := append([]byte{0xEF, 0xBB, 0xBF}, []byte(assSample)...)
	if got := string(DecodeSubtitleToUTF8(utf8BOM)); got != assSample {
		t.Fatalf("UTF-8 BOM mismatch: got %q, want %q", got, assSample)
	}

	// 6. GB18030 / GBK
	gbkText := "1\r\n00:00:01,000 --> 00:00:04,000\r\n你好，月映双语字幕测试！\r\n"
	gb18030Raw, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte(gbkText))
	if err != nil {
		t.Fatalf("encode gb18030 failed: %v", err)
	}
	if got := string(DecodeSubtitleToUTF8(gb18030Raw)); got != gbkText {
		t.Fatalf("GB18030 mismatch: got %q, want %q", got, gbkText)
	}

	// 7. 标准 UTF-8 原样返回
	plainUTF8 := []byte(assSample)
	if got := DecodeSubtitleToUTF8(plainUTF8); !bytes.Equal(got, plainUTF8) {
		t.Fatalf("plain UTF-8 mismatch: got %q, want %q", string(got), assSample)
	}

	// 8. 空切片安全返回
	if got := DecodeSubtitleToUTF8(nil); len(got) != 0 {
		t.Fatalf("expected empty output for nil input, got %v", got)
	}
}
