package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// DecodeConfig 将 toolConfig 严格解码到 dst：
//   - 空输入按空对象 {} 处理；
//   - 拒绝 null（配置必须是 JSON 对象）；
//   - 使用 DisallowUnknownFields 拒绝未知字段；
//   - 拒绝 JSON 值之后的任何多余内容。
func DecodeConfig(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		trimmed = []byte("{}")
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return errors.New("配置必须是 JSON 对象")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("配置包含多余内容")
		}
		return fmt.Errorf("配置包含多余内容: %w", err)
	}
	return nil
}

// MarshalConfig 将规范化后的配置结构序列化为 JSON。
func MarshalConfig(v any) (json.RawMessage, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("序列化配置失败: %w", err)
	}
	return json.RawMessage(raw), nil
}
