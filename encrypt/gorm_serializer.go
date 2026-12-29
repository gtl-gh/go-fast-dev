package encrypt

import (
	"context"
	"fmt"
	"reflect"

	"gorm.io/gorm/schema"
)

// GORMSerializer 实现 GORM schema.SerializerInterface，使模型保持普通 string 字段并标注 gorm:"serializer:enc"。
// 相比 driver.Valuer/sql.Scanner，该接口可直接取得 table 与 db 列名以构造精确 AAD。
// 并发安全：底层 Encryptor 并发安全。
type GORMSerializer struct {
	enc *Encryptor
}

// NewGORMSerializer 创建 GORM 字段加密序列化器。
func NewGORMSerializer(enc *Encryptor) *GORMSerializer {
	return &GORMSerializer{enc: enc}
}

// RegisterGORMSerializer 将加密序列化器注册为指定名称（通常为 "enc"）。
func RegisterGORMSerializer(name string, enc *Encryptor) {
	if name == "" {
		name = "enc"
	}
	schema.RegisterSerializer(name, NewGORMSerializer(enc))
}

// Value 在写入数据库前执行加密。
func (s *GORMSerializer) Value(ctx context.Context, field *schema.Field, dst reflect.Value, fieldValue any) (any, error) {
	if s == nil || s.enc == nil {
		return nil, ErrDisabled
	}
	if fieldValue == nil {
		return nil, nil
	}
	str, ok := extractStringValue(fieldValue)
	if !ok {
		return nil, fmt.Errorf("encrypt: serializer expects string or *string, got %T", fieldValue)
	}
	table, col := fieldCoords(field)
	return s.enc.Encrypt(table, col, str)
}

// Scan 在从数据库读取后执行解密。
func (s *GORMSerializer) Scan(ctx context.Context, field *schema.Field, dst reflect.Value, dbValue any) error {
	if s == nil || s.enc == nil {
		return ErrDisabled
	}
	if dbValue == nil {
		return nil
	}
	var raw string
	switch v := dbValue.(type) {
	case string:
		raw = v
	case []byte:
		raw = string(v)
	default:
		return fmt.Errorf("encrypt: unsupported db value type %T", dbValue)
	}
	table, col := fieldCoords(field)
	plain, err := s.enc.Decrypt(table, col, raw)
	if err != nil {
		return err
	}
	return field.Set(ctx, dst, plain)
}

func fieldCoords(field *schema.Field) (table, col string) {
	if field == nil {
		return "", ""
	}
	if field.Schema != nil {
		table = field.Schema.Table
	}
	col = field.DBName
	return table, col
}

func extractStringValue(v any) (string, bool) {
	switch s := v.(type) {
	case string:
		return s, true
	case *string:
		if s == nil {
			return "", true
		}
		return *s, true
	default:
		return "", false
	}
}
