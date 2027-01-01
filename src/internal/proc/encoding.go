package proc

import (
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

type decoder interface {
	decode(raw []byte) (string, error)
}

type textDecoder struct {
	newTransformer func() transform.Transformer
}

func (d textDecoder) decode(raw []byte) (string, error) {
	out, _, err := transform.Bytes(d.newTransformer(), raw)
	return string(out), err
}

func gbkEncoding() decoder {
	return textDecoder{newTransformer: func() transform.Transformer {
		return simplifiedchinese.GBK.NewDecoder()
	}}
}

// big5Encoding 对应 Python 的 "big5"。
func big5Encoding() decoder {
	return textDecoder{newTransformer: func() transform.Transformer {
		return traditionalchinese.Big5.NewDecoder()
	}}
}
