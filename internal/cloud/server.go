package cloud

import (
	"context"
	"net/http"
	"strings"

	"github.com/yandex-cloud/go-genproto/yandex/cloud/compute/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/dns/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/endpoint"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/iam/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/loadbalancer/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/mdb/postgresql/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/operation"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/resourcemanager/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/vpc/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// NewServer собирает сервер облака и страницу, которая показывает его ресурсы.
// По address провайдер ищет каждый из сервисов.
func NewServer(address string, tls credentials.TransportCredentials) (*grpc.Server, http.Handler) {
	s := newStore()
	server := grpc.NewServer(
		grpc.Creds(tls),
		grpc.UnaryInterceptor(s.intercept),
		grpc.UnknownServiceHandler(refuse),
	)
	endpoint.RegisterApiEndpointServiceServer(server, &endpoints{address: address})
	operation.RegisterOperationServiceServer(server, &operations{store: s})
	vpc.RegisterNetworkServiceServer(server, &networks{store: s})
	vpc.RegisterSubnetServiceServer(server, &subnets{store: s})
	postgresql.RegisterClusterServiceServer(server, &clusters{store: s})
	postgresql.RegisterUserServiceServer(server, &users{store: s})
	postgresql.RegisterDatabaseServiceServer(server, &databases{store: s})
	compute.RegisterImageServiceServer(server, &images{})
	compute.RegisterDiskServiceServer(server, &disks{store: s})
	compute.RegisterInstanceServiceServer(server, &instances{store: s})
	dns.RegisterDnsZoneServiceServer(server, &zones{store: s})
	iam.RegisterServiceAccountServiceServer(server, &serviceAccounts{store: s})
	resourcemanager.RegisterFolderServiceServer(server, &folders{store: s})
	loadbalancer.RegisterTargetGroupServiceServer(server, &targetGroups{store: s})
	loadbalancer.RegisterNetworkLoadBalancerServiceServer(server, &balancers{store: s})
	return server, newConsole(s)
}

// intercept выполняет запросы по одному, потому что Terraform создаёт
// независимые ресурсы одновременно, а проверки и запись должны идти вместе.
func (s *store) intercept(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	response, err := handler(ctx, request)
	// Так отвечают заглушки, созданные генератором для незаполненных методов.
	if status.Code(err) == codes.Unimplemented && strings.HasPrefix(status.Convert(err).Message(), "method ") {
		return nil, unsupportedMethod(info.FullMethod)
	}
	if err != nil {
		return nil, err
	}
	// gRPC сериализует ответ уже без блокировки, а ресурс к этому времени может измениться.
	return proto.Clone(response.(proto.Message)), nil
}

func refuse(_ any, stream grpc.ServerStream) error {
	method, _ := grpc.MethodFromServerStream(stream)
	return unsupportedMethod(method)
}

func unsupportedMethod(fullMethod string) error {
	name := fullMethod[strings.LastIndex(fullMethod, ".")+1:]
	return status.Errorf(codes.Unimplemented, "Эмулятор Yandex Cloud не поддерживает %s", strings.ReplaceAll(name, "/", "."))
}

type endpoints struct {
	endpoint.UnimplementedApiEndpointServiceServer
	address string
}

var serviceNames = []string{
	"endpoint", "operation", "iam", "resource-manager", "resourcemanager", "vpc", "compute", "managed-postgresql",
	"dns", "load-balancer",
}

func (e *endpoints) List(context.Context, *endpoint.ListApiEndpointsRequest) (*endpoint.ListApiEndpointsResponse, error) {
	response := &endpoint.ListApiEndpointsResponse{}
	for _, name := range serviceNames {
		response.Endpoints = append(response.Endpoints, &endpoint.ApiEndpoint{Id: name, Address: e.address})
	}
	return response, nil
}

func (e *endpoints) Get(_ context.Context, request *endpoint.GetApiEndpointRequest) (*endpoint.ApiEndpoint, error) {
	return &endpoint.ApiEndpoint{Id: request.ApiEndpointId, Address: e.address}, nil
}

type operations struct {
	operation.UnimplementedOperationServiceServer
	store *store
}

func (o *operations) Get(_ context.Context, request *operation.GetOperationRequest) (*operation.Operation, error) {
	result, ok := o.store.operations[request.OperationId]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "В эмуляторе Yandex Cloud нет операции с id %q", request.OperationId)
	}
	return result, nil
}
