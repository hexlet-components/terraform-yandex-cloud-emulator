package cloud

import (
	"context"

	"github.com/yandex-cloud/go-genproto/yandex/cloud/compute/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/loadbalancer/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/mdb/postgresql/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/operation"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/vpc/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type networks struct {
	vpc.UnimplementedNetworkServiceServer
	store *store
}

func (n *networks) Get(_ context.Context, request *vpc.GetNetworkRequest) (*vpc.Network, error) {
	return find[*vpc.Network](n.store, request.NetworkId, "сеть")
}

func (n *networks) ListSubnets(_ context.Context, request *vpc.ListNetworkSubnetsRequest) (*vpc.ListNetworkSubnetsResponse, error) {
	response := &vpc.ListNetworkSubnetsResponse{}
	for _, subnet := range list[*vpc.Subnet](n.store) {
		if subnet.NetworkId == request.NetworkId {
			response.Subnets = append(response.Subnets, subnet)
		}
	}
	return response, nil
}

func (n *networks) ListSecurityGroups(context.Context, *vpc.ListNetworkSecurityGroupsRequest) (*vpc.ListNetworkSecurityGroupsResponse, error) {
	return &vpc.ListNetworkSecurityGroupsResponse{}, nil
}

func (n *networks) ListRouteTables(context.Context, *vpc.ListNetworkRouteTablesRequest) (*vpc.ListNetworkRouteTablesResponse, error) {
	return &vpc.ListNetworkRouteTablesResponse{}, nil
}

func (n *networks) Create(_ context.Context, request *vpc.CreateNetworkRequest) (*operation.Operation, error) {
	if err := checkName[*vpc.Network](n.store, request.Name, "", "сеть"); err != nil {
		return nil, err
	}
	network := &vpc.Network{Id: newID("enp"), CreatedAt: timestamppb.Now()}
	copySame(network, request)
	n.store.put(network)
	return n.store.done("Создано: сеть "+network.Name, &vpc.CreateNetworkMetadata{NetworkId: network.Id}, network)
}

func (n *networks) Update(_ context.Context, request *vpc.UpdateNetworkRequest) (*operation.Operation, error) {
	network, err := find[*vpc.Network](n.store, request.NetworkId, "сеть")
	if err != nil {
		return nil, err
	}
	desired := &vpc.Network{}
	copySame(desired, request)
	updated, err := applyMask(network, desired, request.GetUpdateMask().GetPaths())
	if err != nil {
		return nil, err
	}
	if err := checkName[*vpc.Network](n.store, updated.Name, updated.Id, "сеть"); err != nil {
		return nil, err
	}
	n.store.put(updated)
	return n.store.done("Изменено: сеть "+updated.Name, &vpc.UpdateNetworkMetadata{NetworkId: updated.Id}, updated)
}

func (n *networks) Delete(_ context.Context, request *vpc.DeleteNetworkRequest) (*operation.Operation, error) {
	network, err := find[*vpc.Network](n.store, request.NetworkId, "сеть")
	if err != nil {
		return nil, err
	}
	for _, subnet := range list[*vpc.Subnet](n.store) {
		if subnet.NetworkId == network.Id {
			return nil, status.Errorf(codes.FailedPrecondition, "Сеть нельзя удалить, пока в ней есть подсеть %s", subnet.Name)
		}
	}
	for _, cluster := range list[*postgresql.Cluster](n.store) {
		if cluster.NetworkId == network.Id {
			return nil, status.Errorf(codes.FailedPrecondition, "Сеть нельзя удалить, пока в ней есть кластер %s", cluster.Name)
		}
	}
	n.store.remove(network.Id)
	return n.store.done("Удалено: сеть "+network.Name, &vpc.DeleteNetworkMetadata{NetworkId: network.Id}, nil)
}

type subnets struct {
	vpc.UnimplementedSubnetServiceServer
	store *store
}

func (n *subnets) Get(_ context.Context, request *vpc.GetSubnetRequest) (*vpc.Subnet, error) {
	return find[*vpc.Subnet](n.store, request.SubnetId, "подсеть")
}

func (n *subnets) Create(_ context.Context, request *vpc.CreateSubnetRequest) (*operation.Operation, error) {
	if _, err := find[*vpc.Network](n.store, request.NetworkId, "сеть"); err != nil {
		return nil, err
	}
	if err := checkName[*vpc.Subnet](n.store, request.Name, "", "подсеть"); err != nil {
		return nil, err
	}
	subnet := &vpc.Subnet{Id: newID("e9b"), CreatedAt: timestamppb.Now()}
	copySame(subnet, request)
	n.store.put(subnet)
	return n.store.done("Создано: подсеть "+subnet.Name, &vpc.CreateSubnetMetadata{SubnetId: subnet.Id}, subnet)
}

func (n *subnets) Update(_ context.Context, request *vpc.UpdateSubnetRequest) (*operation.Operation, error) {
	subnet, err := find[*vpc.Subnet](n.store, request.SubnetId, "подсеть")
	if err != nil {
		return nil, err
	}
	desired := &vpc.Subnet{}
	copySame(desired, request)
	updated, err := applyMask(subnet, desired, request.GetUpdateMask().GetPaths())
	if err != nil {
		return nil, err
	}
	if err := checkName[*vpc.Subnet](n.store, updated.Name, updated.Id, "подсеть"); err != nil {
		return nil, err
	}
	n.store.put(updated)
	return n.store.done("Изменено: подсеть "+updated.Name, &vpc.UpdateSubnetMetadata{SubnetId: updated.Id}, updated)
}

func (n *subnets) Delete(_ context.Context, request *vpc.DeleteSubnetRequest) (*operation.Operation, error) {
	subnet, err := find[*vpc.Subnet](n.store, request.SubnetId, "подсеть")
	if err != nil {
		return nil, err
	}
	for _, instance := range list[*compute.Instance](n.store) {
		for _, networkInterface := range instance.NetworkInterfaces {
			if networkInterface.SubnetId == subnet.Id {
				return nil, status.Errorf(codes.FailedPrecondition, "Подсеть нельзя удалить, пока в ней есть сервер %s", title(instance))
			}
		}
	}
	for _, server := range n.store.databases {
		for _, host := range server.hosts {
			if host.SubnetId == subnet.Id {
				return nil, status.Errorf(codes.FailedPrecondition, "Подсеть нельзя удалить, пока в ней есть хост базы данных %s", host.Name)
			}
		}
	}
	for _, balancer := range list[*loadbalancer.NetworkLoadBalancer](n.store) {
		for _, listener := range balancer.Listeners {
			if listener.SubnetId == subnet.Id {
				return nil, status.Errorf(codes.FailedPrecondition, "Подсеть нельзя удалить, пока в ней есть балансировщик %s", title(balancer))
			}
		}
	}
	n.store.remove(subnet.Id)
	return n.store.done("Удалено: подсеть "+subnet.Name, &vpc.DeleteSubnetMetadata{SubnetId: subnet.Id}, nil)
}
