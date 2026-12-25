package cloud

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"slices"
	"strings"

	"github.com/yandex-cloud/go-genproto/yandex/cloud/compute/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/loadbalancer/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/operation"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/vpc/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const gibibyte = 1 << 30

// ubuntuImages это общие образы, которые есть в эмуляторе с запуска. Их id
// постоянны, потому что студент переписывает id образа в конфигурацию.
var ubuntuImages = []*compute.Image{
	publicImage("fd8ubuntu2204lts0001", "ubuntu-2204-lts"),
	publicImage("fd8ubuntu2404lts0001", "ubuntu-2404-lts"),
}

func publicImage(id, family string) *compute.Image {
	return &compute.Image{
		Id:                 id,
		FolderId:           "standard-images",
		CreatedAt:          &timestamppb.Timestamp{Seconds: 1764547200},
		Name:               family,
		Family:             family,
		StorageSize:        2 * gibibyte,
		MinDiskSize:        5 * gibibyte,
		Status:             compute.Image_READY,
		Os:                 &compute.Os{Type: compute.Os_LINUX},
		HardwareGeneration: legacyHardware(),
	}
}

func legacyHardware() *compute.HardwareGeneration {
	return &compute.HardwareGeneration{
		Features: &compute.HardwareGeneration_LegacyFeatures{
			LegacyFeatures: &compute.LegacyHardwareFeatures{PciTopology: compute.PCITopology_PCI_TOPOLOGY_V1},
		},
	}
}

type images struct {
	compute.UnimplementedImageServiceServer
}

func findImage(id string) (*compute.Image, error) {
	for _, image := range ubuntuImages {
		if image.Id == id {
			return image, nil
		}
	}
	return nil, status.Errorf(codes.NotFound, "В эмуляторе Yandex Cloud нет образа с id %q", id)
}

func (i *images) Get(_ context.Context, request *compute.GetImageRequest) (*compute.Image, error) {
	return findImage(request.ImageId)
}

func (i *images) GetLatestByFamily(_ context.Context, request *compute.GetImageLatestByFamilyRequest) (*compute.Image, error) {
	var families []string
	for _, image := range ubuntuImages {
		if image.Family == request.Family {
			return image, nil
		}
		families = append(families, image.Family)
	}
	return nil, status.Errorf(codes.NotFound, "В эмуляторе Yandex Cloud нет образа семейства %q, есть %s", request.Family, strings.Join(families, ", "))
}

type disks struct {
	compute.UnimplementedDiskServiceServer
	store *store
}

func (d *disks) Get(_ context.Context, request *compute.GetDiskRequest) (*compute.Disk, error) {
	return find[*compute.Disk](d.store, request.DiskId, "диск")
}

// createDisk достраивает поля, которые облако заполняет само, и сохраняет диск.
func (s *store) createDisk(disk *compute.Disk) error {
	if err := checkName[*compute.Disk](s, disk.Name, "", "диск"); err != nil {
		return err
	}
	image, err := findImage(disk.GetSourceImageId())
	if err != nil {
		return err
	}
	if disk.Size == 0 {
		disk.Size = image.MinDiskSize
	}
	if disk.Size < image.MinDiskSize {
		return status.Errorf(codes.InvalidArgument, "Образу %s нужен диск не меньше %d ГБ", image.Name, image.MinDiskSize/gibibyte)
	}
	if disk.TypeId == "" {
		disk.TypeId = "network-hdd"
	}
	if disk.BlockSize == 0 {
		disk.BlockSize = 4096
	}
	if disk.DiskPlacementPolicy == nil {
		disk.DiskPlacementPolicy = &compute.DiskPlacementPolicy{}
	}
	disk.Id = newID("epd")
	disk.CreatedAt = timestamppb.Now()
	disk.Status = compute.Disk_READY
	disk.HardwareGeneration = legacyHardware()
	s.put(disk)
	return nil
}

func (d *disks) Create(_ context.Context, request *compute.CreateDiskRequest) (*operation.Operation, error) {
	disk := &compute.Disk{Source: &compute.Disk_SourceImageId{SourceImageId: request.GetImageId()}}
	copySame(disk, request)
	if err := d.store.createDisk(disk); err != nil {
		return nil, err
	}
	return d.store.done("Создано: диск "+title(disk), &compute.CreateDiskMetadata{DiskId: disk.Id}, disk)
}

func (d *disks) Update(_ context.Context, request *compute.UpdateDiskRequest) (*operation.Operation, error) {
	disk, err := find[*compute.Disk](d.store, request.DiskId, "диск")
	if err != nil {
		return nil, err
	}
	desired := &compute.Disk{}
	copySame(desired, request)
	updated, err := applyMask(disk, desired, request.GetUpdateMask().GetPaths())
	if err != nil {
		return nil, err
	}
	if updated.Size < disk.Size {
		return nil, status.Error(codes.InvalidArgument, "Размер диска можно только увеличить")
	}
	if err := checkName[*compute.Disk](d.store, updated.Name, updated.Id, "диск"); err != nil {
		return nil, err
	}
	d.store.put(updated)
	return d.store.done("Изменено: диск "+title(updated), &compute.UpdateDiskMetadata{DiskId: updated.Id}, updated)
}

func (d *disks) Delete(_ context.Context, request *compute.DeleteDiskRequest) (*operation.Operation, error) {
	disk, err := find[*compute.Disk](d.store, request.DiskId, "диск")
	if err != nil {
		return nil, err
	}
	if instance := d.store.diskOwner(disk.Id); instance != nil {
		return nil, status.Errorf(codes.FailedPrecondition, "Диск нельзя удалить, пока он подключён к серверу %s", title(instance))
	}
	d.store.remove(disk.Id)
	return d.store.done("Удалено: диск "+title(disk), &compute.DeleteDiskMetadata{DiskId: disk.Id}, nil)
}

func (s *store) diskOwner(id string) *compute.Instance {
	for _, instance := range list[*compute.Instance](s) {
		if instance.GetBootDisk().GetDiskId() == id {
			return instance
		}
	}
	return nil
}

type instances struct {
	compute.UnimplementedInstanceServiceServer
	store *store
}

func (i *instances) find(id string) (*compute.Instance, error) {
	return find[*compute.Instance](i.store, id, "сервер")
}

func (i *instances) Get(_ context.Context, request *compute.GetInstanceRequest) (*compute.Instance, error) {
	return i.find(request.InstanceId)
}

func (i *instances) List(_ context.Context, request *compute.ListInstancesRequest) (*compute.ListInstancesResponse, error) {
	matches, err := nameFilter(request.Filter)
	if err != nil {
		return nil, err
	}
	response := &compute.ListInstancesResponse{}
	for _, instance := range list[*compute.Instance](i.store) {
		if matches(instance.Name) {
			response.Instances = append(response.Instances, instance)
		}
	}
	return response, nil
}

func (i *instances) Create(_ context.Context, request *compute.CreateInstanceRequest) (*operation.Operation, error) {
	if err := checkName[*compute.Instance](i.store, request.Name, "", "сервер"); err != nil {
		return nil, err
	}
	if len(request.SecondaryDiskSpecs)+len(request.FilesystemSpecs)+len(request.LocalDiskSpecs) > 0 {
		return nil, status.Error(codes.Unimplemented, "Эмулятор Yandex Cloud подключает к серверу только загрузочный диск")
	}
	instance := &compute.Instance{}
	copySame(instance, request)
	instance.Id = newID("fhm")
	instance.CreatedAt = timestamppb.Now()
	instance.Status = compute.Instance_RUNNING
	instance.Fqdn = instance.Id + ".auto.internal"
	if request.Hostname != "" {
		instance.Fqdn = request.Hostname + ".ru-central1.internal"
	}
	instance.Resources = instanceResources(request.ResourcesSpec)
	instance.HardwareGeneration = legacyHardware()
	fillDefaults(instance)
	for index, spec := range request.NetworkInterfaceSpecs {
		networkInterface, err := i.store.networkInterface(fmt.Sprint(index), spec)
		if err != nil {
			return nil, err
		}
		instance.NetworkInterfaces = append(instance.NetworkInterfaces, networkInterface)
	}
	// Диск создаётся последним, чтобы отказ в сети не оставил его без сервера.
	disk, err := i.bootDisk(request)
	if err != nil {
		return nil, err
	}
	instance.BootDisk = disk
	i.store.put(instance)
	return i.store.done("Создано: сервер "+title(instance), &compute.CreateInstanceMetadata{InstanceId: instance.Id}, instance)
}

// fillDefaults ставит вложенные сообщения, которые облако присылает всегда.
// Без любого из них провайдер падает с nil pointer.
func fillDefaults(instance *compute.Instance) {
	if instance.SchedulingPolicy == nil {
		instance.SchedulingPolicy = &compute.SchedulingPolicy{}
	}
	if instance.PlacementPolicy == nil {
		instance.PlacementPolicy = &compute.PlacementPolicy{}
	}
	if instance.NetworkSettings == nil {
		instance.NetworkSettings = &compute.NetworkSettings{Type: compute.NetworkSettings_STANDARD}
	}
	if instance.MetadataOptions == nil {
		instance.MetadataOptions = &compute.MetadataOptions{}
	}
	for _, option := range []*compute.MetadataOption{
		&instance.MetadataOptions.GceHttpEndpoint, &instance.MetadataOptions.GceHttpToken,
	} {
		if *option == compute.MetadataOption_METADATA_OPTION_UNSPECIFIED {
			*option = compute.MetadataOption_ENABLED
		}
	}
	for _, option := range []*compute.MetadataOption{
		&instance.MetadataOptions.AwsV1HttpEndpoint, &instance.MetadataOptions.AwsV1HttpToken,
	} {
		if *option == compute.MetadataOption_METADATA_OPTION_UNSPECIFIED {
			*option = compute.MetadataOption_DISABLED
		}
	}
}

func instanceResources(spec *compute.ResourcesSpec) *compute.Resources {
	fraction := spec.GetCoreFraction()
	if fraction == 0 {
		fraction = 100
	}
	return &compute.Resources{Memory: spec.GetMemory(), Cores: spec.GetCores(), CoreFraction: fraction, Gpus: spec.GetGpus()}
}

func (i *instances) bootDisk(request *compute.CreateInstanceRequest) (*compute.AttachedDisk, error) {
	spec := request.GetBootDiskSpec()
	id := spec.GetDiskId()
	if id == "" {
		disk := &compute.Disk{
			FolderId: request.FolderId,
			ZoneId:   request.ZoneId,
			Source:   &compute.Disk_SourceImageId{SourceImageId: spec.GetDiskSpec().GetImageId()},
		}
		copySame(disk, spec.GetDiskSpec())
		if err := i.store.createDisk(disk); err != nil {
			return nil, err
		}
		id = disk.Id
	} else {
		disk, err := find[*compute.Disk](i.store, id, "диск")
		if err != nil {
			return nil, err
		}
		if owner := i.store.diskOwner(id); owner != nil {
			return nil, status.Errorf(codes.FailedPrecondition, "Диск %s уже подключён к серверу %s", title(disk), title(owner))
		}
		if disk.ZoneId != request.ZoneId {
			return nil, status.Errorf(codes.InvalidArgument, "Диск %s находится в зоне %s, а сервер в %s", title(disk), disk.ZoneId, request.ZoneId)
		}
	}
	name := spec.GetDeviceName()
	if name == "" {
		name = id
	}
	return &compute.AttachedDisk{Mode: compute.AttachedDisk_READ_WRITE, DeviceName: name, AutoDelete: spec.GetAutoDelete(), DiskId: id}, nil
}

func (s *store) networkInterface(index string, spec *compute.NetworkInterfaceSpec) (*compute.NetworkInterface, error) {
	subnet, err := find[*vpc.Subnet](s, spec.SubnetId, "подсеть")
	if err != nil {
		return nil, err
	}
	address := spec.GetPrimaryV4AddressSpec().GetAddress()
	if address == "" {
		if address, err = s.freeAddress(subnet); err != nil {
			return nil, err
		}
	}
	result := &compute.NetworkInterface{
		Index:            index,
		MacAddress:       fmt.Sprintf("d0:0d:%02x:%02x:%02x:%02x", rand.N(256), rand.N(256), rand.N(256), rand.N(256)),
		SubnetId:         subnet.Id,
		PrimaryV4Address: &compute.PrimaryAddress{Address: address},
		SecurityGroupIds: spec.SecurityGroupIds,
	}
	if nat := spec.GetPrimaryV4AddressSpec().GetOneToOneNatSpec(); nat != nil {
		result.PrimaryV4Address.OneToOneNat = s.externalAddress(nat.Address)
	}
	return result, nil
}

// freeAddress берёт первый свободный адрес подсети. Первые два занимает облако.
// В listeners передаются слушатели балансировщика, который ещё не сохранён.
func (s *store) freeAddress(subnet *vpc.Subnet, listeners ...*loadbalancer.Listener) (string, error) {
	used := map[string]bool{}
	for _, instance := range list[*compute.Instance](s) {
		for _, networkInterface := range instance.NetworkInterfaces {
			used[networkInterface.GetPrimaryV4Address().GetAddress()] = true
		}
	}
	for _, balancer := range list[*loadbalancer.NetworkLoadBalancer](s) {
		listeners = append(listeners, balancer.Listeners...)
	}
	for _, listener := range listeners {
		used[listener.Address] = true
	}
	for _, block := range subnet.V4CidrBlocks {
		prefix, err := netip.ParsePrefix(block)
		if err != nil {
			return "", status.Errorf(codes.InvalidArgument, "Диапазон адресов %q записан с ошибкой", block)
		}
		address := prefix.Masked().Addr().Next().Next().Next()
		for ; prefix.Contains(address.Next()); address = address.Next() {
			if !used[address.String()] {
				return address.String(), nil
			}
		}
	}
	return "", status.Errorf(codes.ResourceExhausted, "В подсети %s закончились адреса", subnet.Name)
}

// externalAddress выдаёт адреса из 203.0.113.0/24. Диапазон отдан под
// документацию, поэтому чужого сервера по такому адресу нет.
func (s *store) externalAddress(address string) *compute.OneToOneNat {
	if address == "" {
		s.external = s.external%254 + 1
		address = fmt.Sprintf("203.0.113.%d", s.external)
	}
	return &compute.OneToOneNat{Address: address, IpVersion: compute.IpVersion_IPV4}
}

func (i *instances) Update(_ context.Context, request *compute.UpdateInstanceRequest) (*operation.Operation, error) {
	instance, err := i.find(request.InstanceId)
	if err != nil {
		return nil, err
	}
	paths := slices.Clone(request.GetUpdateMask().GetPaths())
	desired := &compute.Instance{Resources: instanceResources(request.ResourcesSpec)}
	copySame(desired, request)
	for index, path := range paths {
		if path != "resources_spec" {
			continue
		}
		if instance.Status != compute.Instance_STOPPED {
			return nil, status.Error(codes.FailedPrecondition, "Ядра и память меняются только у остановленного сервера")
		}
		paths[index] = "resources"
	}
	updated, err := applyMask(instance, desired, paths)
	if err != nil {
		return nil, err
	}
	if err := checkName[*compute.Instance](i.store, updated.Name, updated.Id, "сервер"); err != nil {
		return nil, err
	}
	fillDefaults(updated)
	i.store.put(updated)
	return i.store.done("Изменено: сервер "+title(updated), &compute.UpdateInstanceMetadata{InstanceId: updated.Id}, updated)
}

func (i *instances) Stop(_ context.Context, request *compute.StopInstanceRequest) (*operation.Operation, error) {
	updated, err := i.setStatus(request.InstanceId, compute.Instance_STOPPED)
	if err != nil {
		return nil, err
	}
	return i.store.done("Остановлено: сервер "+title(updated), &compute.StopInstanceMetadata{InstanceId: updated.Id}, nil)
}

func (i *instances) Start(_ context.Context, request *compute.StartInstanceRequest) (*operation.Operation, error) {
	updated, err := i.setStatus(request.InstanceId, compute.Instance_RUNNING)
	if err != nil {
		return nil, err
	}
	return i.store.done("Запущено: сервер "+title(updated), &compute.StartInstanceMetadata{InstanceId: updated.Id}, updated)
}

func (i *instances) setStatus(id string, value compute.Instance_Status) (*compute.Instance, error) {
	instance, err := i.find(id)
	if err != nil {
		return nil, err
	}
	updated := proto.Clone(instance).(*compute.Instance)
	updated.Status = value
	i.store.put(updated)
	return updated, nil
}

// changeInterface отдаёт change копию сервера и его сетевой интерфейс с номером index.
func (i *instances) changeInterface(id, index string, change func(*compute.Instance, *compute.NetworkInterface) error) (*compute.Instance, error) {
	instance, err := i.find(id)
	if err != nil {
		return nil, err
	}
	updated := proto.Clone(instance).(*compute.Instance)
	for _, networkInterface := range updated.NetworkInterfaces {
		if networkInterface.Index != index && index != "" {
			continue
		}
		if err := change(updated, networkInterface); err != nil {
			return nil, err
		}
		i.store.put(updated)
		return updated, nil
	}
	return nil, status.Errorf(codes.NotFound, "У сервера %s нет сетевого интерфейса %s", title(instance), index)
}

func (i *instances) AddOneToOneNat(_ context.Context, request *compute.AddInstanceOneToOneNatRequest) (*operation.Operation, error) {
	updated, err := i.changeInterface(request.InstanceId, request.NetworkInterfaceIndex, func(_ *compute.Instance, target *compute.NetworkInterface) error {
		target.PrimaryV4Address.OneToOneNat = i.store.externalAddress(request.GetOneToOneNatSpec().GetAddress())
		return nil
	})
	if err != nil {
		return nil, err
	}
	return i.store.done("Открыт внешний адрес: сервер "+title(updated), &compute.AddInstanceOneToOneNatMetadata{InstanceId: updated.Id}, updated)
}

func (i *instances) RemoveOneToOneNat(_ context.Context, request *compute.RemoveInstanceOneToOneNatRequest) (*operation.Operation, error) {
	updated, err := i.changeInterface(request.InstanceId, request.NetworkInterfaceIndex, func(_ *compute.Instance, target *compute.NetworkInterface) error {
		target.PrimaryV4Address.OneToOneNat = nil
		return nil
	})
	if err != nil {
		return nil, err
	}
	return i.store.done("Убран внешний адрес: сервер "+title(updated), &compute.RemoveInstanceOneToOneNatMetadata{InstanceId: updated.Id}, updated)
}

func (i *instances) UpdateNetworkInterface(_ context.Context, request *compute.UpdateInstanceNetworkInterfaceRequest) (*operation.Operation, error) {
	if request.PrimaryV6AddressSpec != nil {
		return nil, status.Error(codes.Unimplemented, "Эмулятор Yandex Cloud не поддерживает IPv6")
	}
	updated, err := i.changeInterface(request.InstanceId, request.NetworkInterfaceIndex, func(instance *compute.Instance, target *compute.NetworkInterface) error {
		spec := &compute.NetworkInterfaceSpec{SubnetId: target.SubnetId, SecurityGroupIds: target.SecurityGroupIds}
		readdress := false
		for _, path := range request.GetUpdateMask().GetPaths() {
			switch field, _, _ := strings.Cut(path, "."); field {
			case "subnet_id":
				spec.SubnetId, readdress = request.SubnetId, true
			case "primary_v4_address_spec":
				readdress = true
			case "security_group_ids":
				spec.SecurityGroupIds = request.SecurityGroupIds
			case "primary_v6_address_spec":
			default:
				return unsupportedField(path)
			}
		}
		if !readdress {
			target.SecurityGroupIds = spec.SecurityGroupIds
			return nil
		}
		if instance.Status != compute.Instance_STOPPED {
			return status.Error(codes.FailedPrecondition, "Подсеть и адрес меняются только у остановленного сервера")
		}
		spec.PrimaryV4AddressSpec = request.PrimaryV4AddressSpec
		moved, err := i.store.networkInterface(target.Index, spec)
		if err != nil {
			return err
		}
		moved.MacAddress = target.MacAddress
		proto.Reset(target)
		proto.Merge(target, moved)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return i.store.done("Изменена сеть: сервер "+title(updated), &compute.UpdateInstanceNetworkInterfaceMetadata{InstanceId: updated.Id}, updated)
}

func (i *instances) Delete(_ context.Context, request *compute.DeleteInstanceRequest) (*operation.Operation, error) {
	instance, err := i.find(request.InstanceId)
	if err != nil {
		return nil, err
	}
	i.store.remove(instance.Id)
	if disk, err := find[*compute.Disk](i.store, instance.BootDisk.DiskId, "диск"); err == nil && instance.BootDisk.AutoDelete {
		i.store.remove(disk.Id)
		i.store.record("Удалено вместе с сервером: диск " + title(disk))
	}
	return i.store.done("Удалено: сервер "+title(instance), &compute.DeleteInstanceMetadata{InstanceId: instance.Id}, nil)
}

// title называет ресурс в событии. Имя в облаке необязательно, тогда остаётся id.
func title(item resource) string {
	if item.GetName() != "" {
		return item.GetName()
	}
	return item.GetId()
}
