package cloud

import (
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// applyMask возвращает копию current с полями из paths, взятыми у desired.
// Незнакомое поле отклоняет всё изменение. Молча пропущенное поле дало бы
// бесконечную правку: apply успешен, а следующий plan предлагает то же самое.
func applyMask[T proto.Message](current, desired T, paths []string) (T, error) {
	updated := proto.Clone(current).(T)
	for _, path := range paths {
		if !copyPath(updated.ProtoReflect(), desired.ProtoReflect(), strings.Split(path, ".")) {
			return current, unsupportedField(path)
		}
	}
	return updated, nil
}

// pathsOr возвращает поля маски. Запрос без маски меняет все поля из fields.
func pathsOr(mask *fieldmaskpb.FieldMask, fields ...string) []string {
	if paths := mask.GetPaths(); len(paths) > 0 {
		return paths
	}
	return fields
}

func unsupportedField(path string) error {
	return status.Errorf(codes.Unimplemented, "Эмулятор Yandex Cloud не умеет менять поле %s", path)
}

func copyPath(target, source protoreflect.Message, path []string) bool {
	field := target.Descriptor().Fields().ByName(protoreflect.Name(path[0]))
	if field == nil {
		return false
	}
	if len(path) > 1 {
		if field.Message() == nil || field.IsList() || field.IsMap() {
			return false
		}
		return copyPath(target.Mutable(field).Message(), source.Get(field).Message(), path[1:])
	}
	if source.Has(field) {
		target.Set(field, source.Get(field))
	} else {
		target.Clear(field)
	}
	return true
}

// copySame переносит в target одноимённые поля source того же типа. Запрос на
// создание и сам ресурс в API Yandex описаны разными сообщениями с общими полями.
func copySame(target, source proto.Message) {
	to, from := target.ProtoReflect(), source.ProtoReflect()
	from.Range(func(field protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		same := to.Descriptor().Fields().ByName(field.Name())
		if same != nil && sameType(same, field) {
			to.Set(same, value)
		}
		return true
	})
}

func sameType(a, b protoreflect.FieldDescriptor) bool {
	if a.Kind() != b.Kind() || a.Cardinality() != b.Cardinality() || a.IsMap() != b.IsMap() {
		return false
	}
	if a.IsMap() {
		return sameType(a.MapKey(), b.MapKey()) && sameType(a.MapValue(), b.MapValue())
	}
	if a.Message() != nil {
		return a.Message().FullName() == b.Message().FullName()
	}
	return a.Enum() == nil || a.Enum().FullName() == b.Enum().FullName()
}
