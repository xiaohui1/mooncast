package quark

import (
	"bytes"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

// DecodeSubtitleToUTF8 自动识别常见字幕编码（UTF-16 LE/BE 含或不含 BOM、UTF-8 BOM、UTF-8、GB18030/GBK）并规范化为无 BOM 的 UTF-8。
func DecodeSubtitleToUTF8(raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}

	// 1. UTF-16 LE BOM (FF FE)
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		if decoded, err := unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewDecoder().Bytes(raw[2:]); err == nil {
			return decoded
		}
		return raw
	}

	// 2. UTF-16 BE BOM (FE FF)
	if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
		if decoded, err := unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM).NewDecoder().Bytes(raw[2:]); err == nil {
			return decoded
		}
		return raw
	}

	// 3. UTF-8 BOM (EF BB BF)
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		trimmed := raw[3:]
		if utf8.Valid(trimmed) {
			return trimmed
		}
		if decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(trimmed); err == nil {
			return decoded
		}
		return trimmed
	}

	// 4. 无 BOM UTF-16 启发式检测：统计前 256 字节中奇偶索引的 NUL(\x00) 占比
	if len(raw) >= 4 {
		sample := raw
		if len(sample) > 256 {
			sample = sample[:256]
		}
		var evenCount, evenNull, oddCount, oddNull int
		for i, b := range sample {
			if i%2 == 0 {
				evenCount++
				if b == 0x00 {
					evenNull++
				}
			} else {
				oddCount++
				if b == 0x00 {
					oddNull++
				}
			}
		}
		// UTF-16 LE 的 ASCII 字符高字节 0x00 位于奇数位；UTF-16 BE 位于偶数位
		if oddCount > 0 && evenCount > 0 {
			if oddNull*100 >= oddCount*30 && evenNull*100 < evenCount*5 {
				if decoded, err := unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewDecoder().Bytes(raw); err == nil {
					return decoded
				}
			} else if evenNull*100 >= evenCount*30 && oddNull*100 < oddCount*5 {
				if decoded, err := unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM).NewDecoder().Bytes(raw); err == nil {
					return decoded
				}
			}
		}
	}

	// 5. 标准 UTF-8 原样返回
	if utf8.Valid(raw) {
		return raw
	}

	// 6. 非法 UTF-8 回退尝试 GB18030 / GBK 解码
	if decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(raw); err == nil && !bytes.Equal(decoded, raw) {
		return decoded
	}
	return raw
}
