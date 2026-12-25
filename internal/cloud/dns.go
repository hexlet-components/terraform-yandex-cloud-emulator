package cloud

import (
	"context"
	"net/netip"
	"slices"
	"strings"

	"github.com/yandex-cloud/go-genproto/yandex/cloud/dns/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/operation"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/vpc/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type zones struct {
	dns.UnimplementedDnsZoneServiceServer
	store *store
}

func (z *zones) find(id string) (*dns.DnsZone, error) {
	return find[*dns.DnsZone](z.store, id, "зона DNS")
}

func (z *zones) Get(_ context.Context, request *dns.GetDnsZoneRequest) (*dns.DnsZone, error) {
	return z.find(request.DnsZoneId)
}

func (z *zones) List(_ context.Context, request *dns.ListDnsZonesRequest) (*dns.ListDnsZonesResponse, error) {
	matches, err := nameFilter(request.Filter)
	if err != nil {
		return nil, err
	}
	response := &dns.ListDnsZonesResponse{}
	for _, zone := range list[*dns.DnsZone](z.store) {
		if matches(zone.Name) {
			response.DnsZones = append(response.DnsZones, zone)
		}
	}
	return response, nil
}

func (z *zones) checkNetworks(zone *dns.DnsZone) error {
	for _, id := range zone.GetPrivateVisibility().GetNetworkIds() {
		if _, err := find[*vpc.Network](z.store, id, "сеть"); err != nil {
			return err
		}
	}
	return nil
}

func (z *zones) Create(_ context.Context, request *dns.CreateDnsZoneRequest) (*operation.Operation, error) {
	if err := checkName[*dns.DnsZone](z.store, request.Name, "", "зона DNS"); err != nil {
		return nil, err
	}
	zone := &dns.DnsZone{Id: newID("dns"), CreatedAt: timestamppb.Now()}
	copySame(zone, request)
	if err := z.checkNetworks(zone); err != nil {
		return nil, err
	}
	z.store.put(zone)
	return z.store.done("Создано: зона DNS "+zone.Zone, &dns.CreateDnsZoneMetadata{DnsZoneId: zone.Id}, zone)
}

func (z *zones) Update(_ context.Context, request *dns.UpdateDnsZoneRequest) (*operation.Operation, error) {
	zone, err := z.find(request.DnsZoneId)
	if err != nil {
		return nil, err
	}
	desired := &dns.DnsZone{}
	copySame(desired, request)
	updated, err := applyMask(zone, desired, pathsOr(request.UpdateMask,
		"name", "description", "labels", "private_visibility", "public_visibility", "deletion_protection"))
	if err != nil {
		return nil, err
	}
	if err := checkName[*dns.DnsZone](z.store, updated.Name, updated.Id, "зона DNS"); err != nil {
		return nil, err
	}
	if err := z.checkNetworks(updated); err != nil {
		return nil, err
	}
	z.store.put(updated)
	return z.store.done("Изменено: зона DNS "+updated.Zone, &dns.UpdateDnsZoneMetadata{DnsZoneId: updated.Id}, updated)
}

func (z *zones) Delete(_ context.Context, request *dns.DeleteDnsZoneRequest) (*operation.Operation, error) {
	zone, err := z.find(request.DnsZoneId)
	if err != nil {
		return nil, err
	}
	if zone.DeletionProtection {
		return nil, status.Errorf(codes.FailedPrecondition, "У зоны DNS %s включена защита от удаления", zone.Zone)
	}
	z.store.remove(zone.Id)
	delete(z.store.records, zone.Id)
	return z.store.done("Удалено: зона DNS "+zone.Zone, &dns.DeleteDnsZoneMetadata{DnsZoneId: zone.Id}, nil)
}

// fullName дописывает зону к короткому имени. Точка на конце означает, что имя уже полное.
func fullName(zone *dns.DnsZone, name string) string {
	if strings.HasSuffix(name, ".") {
		return name
	}
	return name + "." + zone.Zone
}

func recordIndex(records []*dns.RecordSet, name, kind string) int {
	return slices.IndexFunc(records, func(record *dns.RecordSet) bool {
		return record.Name == name && record.Type == kind
	})
}

func (z *zones) GetRecordSet(_ context.Context, request *dns.GetDnsZoneRecordSetRequest) (*dns.RecordSet, error) {
	zone, err := z.find(request.DnsZoneId)
	if err != nil {
		return nil, err
	}
	name := fullName(zone, request.Name)
	records := z.store.records[zone.Id]
	index := recordIndex(records, name, request.Type)
	if index < 0 {
		return nil, missingRecord(zone, name, request.Type)
	}
	return records[index], nil
}

func missingRecord(zone *dns.DnsZone, name, kind string) error {
	return status.Errorf(codes.NotFound, "В зоне DNS %s нет записи %s %s", zone.Zone, kind, name)
}

// UpdateRecordSets удаляет и добавляет записи одним запросом. Правку записи
// провайдер присылает как удаление старой вместе с добавлением новой.
func (z *zones) UpdateRecordSets(_ context.Context, request *dns.UpdateRecordSetsRequest) (*operation.Operation, error) {
	zone, err := z.find(request.DnsZoneId)
	if err != nil {
		return nil, err
	}
	records := slices.Clone(z.store.records[zone.Id])
	var deleted, added []string
	for _, record := range request.Deletions {
		name := fullName(zone, record.Name)
		index := recordIndex(records, name, record.Type)
		if index < 0 {
			return nil, missingRecord(zone, name, record.Type)
		}
		records = slices.Delete(records, index, index+1)
		deleted = append(deleted, record.Type+" "+name)
	}
	for _, addition := range request.Additions {
		record := proto.Clone(addition).(*dns.RecordSet)
		record.Name = fullName(zone, record.Name)
		if err := checkRecord(zone, record); err != nil {
			return nil, err
		}
		if recordIndex(records, record.Name, record.Type) >= 0 {
			return nil, status.Errorf(codes.AlreadyExists, "В зоне DNS %s уже есть запись %s %s", zone.Zone, record.Type, record.Name)
		}
		records = append(records, record)
		added = append(added, record.Type+" "+record.Name)
	}
	z.store.records[zone.Id] = records
	return z.store.done(recordEvent(deleted, added), &dns.UpdateRecordSetsMetadata{},
		&dns.RecordSetDiff{Additions: request.Additions, Deletions: request.Deletions})
}

func recordEvent(deleted, added []string) string {
	switch {
	case len(deleted) == 0:
		return "Создано: запись DNS " + strings.Join(added, ", ")
	case len(added) == 0:
		return "Удалено: запись DNS " + strings.Join(deleted, ", ")
	default:
		return "Изменено: запись DNS " + strings.Join(added, ", ")
	}
}

func checkRecord(zone *dns.DnsZone, record *dns.RecordSet) error {
	if record.Name != zone.Zone && !strings.HasSuffix(record.Name, "."+zone.Zone) {
		return status.Errorf(codes.InvalidArgument, "Запись %s не относится к зоне %s", record.Name, zone.Zone)
	}
	for _, value := range record.Data {
		address, err := netip.ParseAddr(value)
		if record.Type == "A" && (err != nil || !address.Is4()) {
			return status.Errorf(codes.InvalidArgument, "Записи A %s нужен адрес IPv4, а указано %q", record.Name, value)
		}
		if record.Type == "AAAA" && (err != nil || !address.Is6()) {
			return status.Errorf(codes.InvalidArgument, "Записи AAAA %s нужен адрес IPv6, а указано %q", record.Name, value)
		}
	}
	return nil
}
