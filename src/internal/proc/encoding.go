package proc

import (
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

// 编码适配层：把 x/text 的解码器包装成"能判断这种编码成不成立"的形态。
//
// 为什么不能只看 error：x/text 的解码器遇到非法字节会**替换成 U+FFFD 并继续**（不报错），
// 而 Python 的 `bytes.decode("gbk")` 是**严格**的（非法即抛）。所以判据是
// "没有 error **且** 结果里没有 U+FFFD"（见 decodeStrict）。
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

// gbkEncoding 对应 Python 的 "gbk" / "cp936"（x/text 里两者同一套 GBK 码表；
// Python 的 cp936 是 GBK 的超集，极少数边缘码位会有差异 —— 见 docs/dev/go-architecture.md §10）。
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
