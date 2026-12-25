package cloud

import (
	"context"
	"net/netip"

	"github.com/yandex-cloud/go-genproto/yandex/cloud/loadbalancer/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/operation"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/vpc/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const defaultRegion = "ru-central1"

type targetGroups struct {
	loadbalancer.UnimplementedTargetGroupServiceServer
	store *store
}

func (g *targetGroups) find(id string) (*loadbalancer.TargetGroup, error) {
	return find[*loadbalancer.TargetGroup](g.store, id, "целевая группа")
}

func (g *targetGroups) Get(_ context.Context, request *loadbalancer.GetTargetGroupRequest) (*loadbalancer.TargetGroup, error) {
	return g.find(request.TargetGroupId)
}

func (g *targetGroups) checkTargets(group *loadbalancer.TargetGroup) error {
	seen := map[string]bool{}
	for _, target := range group.Targets {
		subnet, err := find[*vpc.Subnet](g.store, target.SubnetId, "подсеть")
		if err != nil {
			return err
		}
		if err := checkAddress(subnet, target.Address); err != nil {
			return err
		}
		key := target.SubnetId + "/" + target.Address
		if seen[key] {
			return status.Errorf(codes.InvalidArgument, "Адрес %s указан в целевой группе дважды", target.Address)
		}
		seen[key] = true
	}
	return nil
}

func checkAddress(subnet *vpc.Subnet, address string) error {
	parsed, err := netip.ParseAddr(address)
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "Адрес %q записан с ошибкой", address)
	}
	for _, block := range subnet.V4CidrBlocks {
		if prefix, err := netip.ParsePrefix(block); err == nil && prefix.Contains(parsed) {
			return nil
		}
	}
	return status.Errorf(codes.InvalidArgument, "Адрес %s не входит в подсеть %s", address, title(subnet))
}

func (g *targetGroups) Create(_ context.Context, request *loadbalancer.CreateTargetGroupRequest) (*operation.Operation, error) {
	if err := checkName[*loadbalancer.TargetGroup](g.store, request.Name, "", "целевая группа"); err != nil {
		return nil, err
	}
	group := &loadbalancer.TargetGroup{Id: newID("enp"), CreatedAt: timestamppb.Now(), RegionId: defaultRegion}
	copySame(group, request)
	if err := g.checkTargets(group); err != nil {
		return nil, err
	}
	g.store.put(group)
	return g.store.done("Создано: целевая группа "+title(group), &loadbalancer.CreateTargetGroupMetadata{TargetGroupId: group.Id}, group)
}

func (g *targetGroups) Update(_ context.Context, request *loadbalancer.UpdateTargetGroupRequest) (*operation.Operation, error) {
	group, err := g.find(request.TargetGroupId)
	if err != nil {
		return nil, err
	}
	desired := &loadbalancer.TargetGroup{}
	copySame(desired, request)
	updated, err := applyMask(group, desired, pathsOr(request.UpdateMask, "name", "description", "labels", "targets"))
	if err != nil {
		return nil, err
	}
	if err := checkName[*loadbalancer.TargetGroup](g.store, updated.Name, updated.Id, "целевая группа"); err != nil {
		return nil, err
	}
	if err := g.checkTargets(updated); err != nil {
		return nil, err
	}
	g.store.put(updated)
	return g.store.done("Изменено: целевая группа "+title(updated), &loadbalancer.UpdateTargetGroupMetadata{TargetGroupId: updated.Id}, updated)
}

func (g *targetGroups) Delete(_ context.Context, request *loadbalancer.DeleteTargetGroupRequest) (*operation.Operation, error) {
	group, err := g.find(request.TargetGroupId)
	if err != nil {
		return nil, err
	}
	for _, balancer := range list[*loadbalancer.NetworkLoadBalancer](g.store) {
		for _, attached := range balancer.AttachedTargetGroups {
			if attached.TargetGroupId == group.Id {
				return nil, status.Errorf(codes.FailedPrecondition, "Целевую группу нельзя удалить, пока она подключена к балансировщику %s", title(balancer))
			}
		}
	}
	g.store.remove(group.Id)
	return g.store.done("Удалено: целевая группа "+title(group), &loadbalancer.DeleteTargetGroupMetadata{TargetGroupId: group.Id}, nil)
}

type balancers struct {
	loadbalancer.UnimplementedNetworkLoadBalancerServiceServer
	store *store
}

func (b *balancers) find(id string) (*loadbalancer.NetworkLoadBalancer, error) {
	return find[*loadbalancer.NetworkLoadBalancer](b.store, id, "балансировщик")
}

func (b *balancers) Get(_ context.Context, request *loadbalancer.GetNetworkLoadBalancerRequest) (*loadbalancer.NetworkLoadBalancer, error) {
	return b.find(request.NetworkLoadBalancerId)
}

func (b *balancers) Create(_ context.Context, request *loadbalancer.CreateNetworkLoadBalancerRequest) (*operation.Operation, error) {
	if err := checkName[*loadbalancer.NetworkLoadBalancer](b.store, request.Name, "", "балансировщик"); err != nil {
		return nil, err
	}
	balancer := &loadbalancer.NetworkLoadBalancer{
		Id: newID("enp"), CreatedAt: timestamppb.Now(), RegionId: defaultRegion, Status: loadbalancer.NetworkLoadBalancer_ACTIVE,
	}
	copySame(balancer, request)
	if err := b.checkGroups(balancer); err != nil {
		return nil, err
	}
	listeners, err := b.listeners(balancer, request.ListenerSpecs)
	if err != nil {
		return nil, err
	}
	balancer.Listeners = listeners
	b.store.put(balancer)
	return b.store.done("Создано: балансировщик "+title(balancer),
		&loadbalancer.CreateNetworkLoadBalancerMetadata{NetworkLoadBalancerId: balancer.Id}, balancer)
}

func (b *balancers) Update(_ context.Context, request *loadbalancer.UpdateNetworkLoadBalancerRequest) (*operation.Operation, error) {
	balancer, err := b.find(request.NetworkLoadBalancerId)
	if err != nil {
		return nil, err
	}
	// Провайдер не присылает маску, то есть меняет все поля сразу.
	if paths := request.GetUpdateMask().GetPaths(); len(paths) > 0 {
		return nil, unsupportedField(paths[0])
	}
	desired := &loadbalancer.NetworkLoadBalancer{}
	copySame(desired, request)
	updated, err := applyMask(balancer, desired, []string{
		"name", "description", "labels", "attached_target_groups", "deletion_protection", "allow_zonal_shift",
	})
	if err != nil {
		return nil, err
	}
	if err := checkName[*loadbalancer.NetworkLoadBalancer](b.store, updated.Name, updated.Id, "балансировщик"); err != nil {
		return nil, err
	}
	if err := b.checkGroups(updated); err != nil {
		return nil, err
	}
	if updated.Listeners, err = b.listeners(balancer, request.ListenerSpecs); err != nil {
		return nil, err
	}
	b.store.put(updated)
	return b.store.done("Изменено: балансировщик "+title(updated),
		&loadbalancer.UpdateNetworkLoadBalancerMetadata{NetworkLoadBalancerId: updated.Id}, updated)
}

func (b *balancers) Delete(_ context.Context, request *loadbalancer.DeleteNetworkLoadBalancerRequest) (*operation.Operation, error) {
	balancer, err := b.find(request.NetworkLoadBalancerId)
	if err != nil {
		return nil, err
	}
	if balancer.DeletionProtection {
		return nil, status.Errorf(codes.FailedPrecondition, "У балансировщика %s включена защита от удаления", title(balancer))
	}
	b.store.remove(balancer.Id)
	return b.store.done("Удалено: балансировщик "+title(balancer),
		&loadbalancer.DeleteNetworkLoadBalancerMetadata{NetworkLoadBalancerId: balancer.Id}, nil)
}

func (b *balancers) checkGroups(balancer *loadbalancer.NetworkLoadBalancer) error {
	for _, attached := range balancer.AttachedTargetGroups {
		if _, err := find[*loadbalancer.TargetGroup](b.store, attached.TargetGroupId, "целевая группа"); err != nil {
			return err
		}
		for _, check := range attached.HealthChecks {
			if check.Options == nil {
				return status.Errorf(codes.InvalidArgument, "У проверки %s нет блока http_options или tcp_options", check.Name)
			}
		}
	}
	return nil
}

// listeners собирает слушателей по описанию. Адрес, который облако уже выдало
// слушателю с тем же именем, остаётся за ним.
func (b *balancers) listeners(balancer *loadbalancer.NetworkLoadBalancer, specs []*loadbalancer.ListenerSpec) ([]*loadbalancer.Listener, error) {
	previous := map[string]*loadbalancer.Listener{}
	for _, listener := range balancer.Listeners {
		previous[listener.Name] = listener
	}
	var result []*loadbalancer.Listener
	names := map[string]bool{}
	for _, spec := range specs {
		if names[spec.Name] {
			return nil, status.Errorf(codes.InvalidArgument, "У балансировщика два слушателя с именем %s", spec.Name)
		}
		names[spec.Name] = true
		listener := &loadbalancer.Listener{IpVersion: loadbalancer.IpVersion_IPV4}
		copySame(listener, spec)
		if listener.TargetPort == 0 {
			listener.TargetPort = listener.Port
		}
		var err error
		if balancer.Type == loadbalancer.NetworkLoadBalancer_INTERNAL {
			err = b.internalAddress(listener, spec, previous[spec.Name], result)
		} else {
			err = b.externalAddress(listener, spec, previous[spec.Name])
		}
		if err != nil {
			return nil, err
		}
		result = append(result, listener)
	}
	return result, nil
}

func (b *balancers) externalAddress(listener *loadbalancer.Listener, spec *loadbalancer.ListenerSpec, previous *loadbalancer.Listener) error {
	address := spec.GetExternalAddressSpec()
	if address == nil {
		return status.Errorf(codes.InvalidArgument, "У слушателя %s нет блока external_address_spec, он нужен внешнему балансировщику", spec.Name)
	}
	if address.IpVersion == loadbalancer.IpVersion_IPV6 {
		return status.Error(codes.Unimplemented, "Эмулятор Yandex Cloud не поддерживает IPv6")
	}
	switch {
	case address.Address != "":
		listener.Address = address.Address
	case previous != nil:
		listener.Address = previous.Address
	default:
		listener.Address = b.store.externalAddress("").Address
	}
	return nil
}

func (b *balancers) internalAddress(
	listener *loadbalancer.Listener, spec *loadbalancer.ListenerSpec, previous *loadbalancer.Listener, neighbours []*loadbalancer.Listener,
) error {
	address := spec.GetInternalAddressSpec()
	if address == nil {
		return status.Errorf(codes.InvalidArgument, "У слушателя %s нет блока internal_address_spec, он нужен внутреннему балансировщику", spec.Name)
	}
	if address.IpVersion == loadbalancer.IpVersion_IPV6 {
		return status.Error(codes.Unimplemented, "Эмулятор Yandex Cloud не поддерживает IPv6")
	}
	subnet, err := find[*vpc.Subnet](b.store, address.SubnetId, "подсеть")
	if err != nil {
		return err
	}
	listener.SubnetId = subnet.Id
	switch {
	case address.Address != "":
		listener.Address = address.Address
		return checkAddress(subnet, address.Address)
	case previous != nil && previous.SubnetId == subnet.Id:
		listener.Address = previous.Address
	default:
		listener.Address, err = b.store.freeAddress(subnet, neighbours...)
	}
	return err
}
