// Package cloud отвечает провайдеру Yandex по gRPC и хранит ресурсы в памяти.
package cloud

import (
	"crypto/rand"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/yandex-cloud/go-genproto/yandex/cloud/access"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/dns/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/operation"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// resource это любой ресурс облака с собственным id.
type resource interface {
	proto.Message
	GetId() string
	GetName() string
}

// store хранит всё состояние облака. Блокировку держит перехватчик gRPC на
// время всего запроса, поэтому методы хранилища сами её не берут.
type store struct {
	mu        sync.Mutex
	resources map[string]resource
	order     []string
	databases map[string]*databaseServer
	// records это записи DNS по id зоны, bindings это роли по id каталога
	records    map[string][]*dns.RecordSet
	bindings   map[string][]*access.AccessBinding
	operations map[string]*operation.Operation
	events     []event
	external   int
}

// event это строка журнала на странице.
type event struct {
	Time string `json:"time"`
	Text string `json:"text"`
}

const maxEvents = 30

func (s *store) record(text string) {
	s.events = append(s.events, event{Time: time.Now().Format(time.TimeOnly), Text: text})
	if len(s.events) > maxEvents {
		s.events = s.events[len(s.events)-maxEvents:]
	}
	log.Print(text)
}

func newStore() *store {
	return &store{
		resources:  map[string]resource{},
		databases:  map[string]*databaseServer{},
		records:    map[string][]*dns.RecordSet{},
		bindings:   map[string][]*access.AccessBinding{},
		operations: map[string]*operation.Operation{},
	}
}

const idAlphabet = "abcdefghijklmnopqrstuv0123456789"

// newID повторяет вид идентификаторов Yandex Cloud: префикс и 17 знаков.
func newID(prefix string) string {
	random := make([]byte, 17)
	rand.Read(random)
	for i, value := range random {
		random[i] = idAlphabet[int(value)%len(idAlphabet)]
	}
	return prefix + string(random)
}

func find[T resource](s *store, id, kind string) (T, error) {
	item, ok := s.resources[id].(T)
	if !ok {
		return item, status.Errorf(codes.NotFound, "В эмуляторе Yandex Cloud нет ресурса (%s) с id %q", kind, id)
	}
	return item, nil
}

// list возвращает ресурсы одного типа в порядке создания.
func list[T resource](s *store) []T {
	var items []T
	for _, id := range s.order {
		if item, ok := s.resources[id].(T); ok {
			items = append(items, item)
		}
	}
	return items
}

// checkName повторяет правило облака: имя ресурса одного вида в каталоге одно.
func checkName[T resource](s *store, name, id, kind string) error {
	for _, item := range list[T](s) {
		if name != "" && item.GetName() == name && item.GetId() != id {
			return status.Errorf(codes.AlreadyExists, "В эмуляторе Yandex Cloud уже есть %s с именем %s", kind, name)
		}
	}
	return nil
}

// nameFilter разбирает фильтр вида name = "web-1", которым провайдер ищет ресурс по имени.
func nameFilter(filter string) (func(name string) bool, error) {
	if filter == "" {
		return func(string) bool { return true }, nil
	}
	field, value, _ := strings.Cut(filter, "=")
	if strings.TrimSpace(field) != "name" {
		return nil, status.Errorf(codes.Unimplemented, "Эмулятор Yandex Cloud не понимает фильтр %s", filter)
	}
	wanted := strings.Trim(strings.TrimSpace(value), "\"'")
	return func(name string) bool { return name == wanted }, nil
}

func (s *store) put(item resource) {
	if _, ok := s.resources[item.GetId()]; !ok {
		s.order = append(s.order, item.GetId())
	}
	s.resources[item.GetId()] = item
}

func (s *store) remove(id string) {
	delete(s.resources, id)
	for i, other := range s.order {
		if other == id {
			s.order = append(s.order[:i], s.order[i+1:]...)
			return
		}
	}
}

// done записывает завершённую операцию. Без response операция отдаёт Empty.
func (s *store) done(event string, metadata, response proto.Message) (*operation.Operation, error) {
	if response == nil {
		response = &emptypb.Empty{}
	}
	packedMetadata, err := anypb.New(metadata)
	if err != nil {
		return nil, fmt.Errorf("упаковать метаданные операции: %w", err)
	}
	packedResponse, err := anypb.New(response)
	if err != nil {
		return nil, fmt.Errorf("упаковать ответ операции: %w", err)
	}
	now := timestamppb.Now()
	result := &operation.Operation{
		Id:          newID("opr"),
		Description: event,
		CreatedAt:   now,
		ModifiedAt:  now,
		Done:        true,
		Metadata:    packedMetadata,
		Result:      &operation.Operation_Response{Response: packedResponse},
	}
	s.operations[result.Id] = result
	s.record(event)
	return result, nil
}
