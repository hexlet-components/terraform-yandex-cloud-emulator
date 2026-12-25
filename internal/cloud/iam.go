package cloud

import (
	"context"
	"slices"

	"github.com/yandex-cloud/go-genproto/yandex/cloud/access"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/iam/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/operation"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/resourcemanager/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type serviceAccounts struct {
	iam.UnimplementedServiceAccountServiceServer
	store *store
}

func (a *serviceAccounts) find(id string) (*iam.ServiceAccount, error) {
	return find[*iam.ServiceAccount](a.store, id, "сервисный аккаунт")
}

func (a *serviceAccounts) Get(_ context.Context, request *iam.GetServiceAccountRequest) (*iam.ServiceAccount, error) {
	return a.find(request.ServiceAccountId)
}

func (a *serviceAccounts) List(_ context.Context, request *iam.ListServiceAccountsRequest) (*iam.ListServiceAccountsResponse, error) {
	matches, err := nameFilter(request.Filter)
	if err != nil {
		return nil, err
	}
	response := &iam.ListServiceAccountsResponse{}
	for _, account := range list[*iam.ServiceAccount](a.store) {
		if matches(account.Name) {
			response.ServiceAccounts = append(response.ServiceAccounts, account)
		}
	}
	return response, nil
}

func (a *serviceAccounts) Create(_ context.Context, request *iam.CreateServiceAccountRequest) (*operation.Operation, error) {
	if err := checkName[*iam.ServiceAccount](a.store, request.Name, "", "сервисный аккаунт"); err != nil {
		return nil, err
	}
	account := &iam.ServiceAccount{Id: newID("aje"), CreatedAt: timestamppb.Now(), Status: iam.ServiceAccount_ACTIVE}
	copySame(account, request)
	a.store.put(account)
	return a.store.done("Создано: сервисный аккаунт "+account.Name, &iam.CreateServiceAccountMetadata{ServiceAccountId: account.Id}, account)
}

func (a *serviceAccounts) Update(_ context.Context, request *iam.UpdateServiceAccountRequest) (*operation.Operation, error) {
	account, err := a.find(request.ServiceAccountId)
	if err != nil {
		return nil, err
	}
	desired := &iam.ServiceAccount{}
	copySame(desired, request)
	updated, err := applyMask(account, desired, pathsOr(request.UpdateMask, "name", "description", "labels", "expires_at"))
	if err != nil {
		return nil, err
	}
	if err := checkName[*iam.ServiceAccount](a.store, updated.Name, updated.Id, "сервисный аккаунт"); err != nil {
		return nil, err
	}
	a.store.put(updated)
	return a.store.done("Изменено: сервисный аккаунт "+updated.Name, &iam.UpdateServiceAccountMetadata{ServiceAccountId: updated.Id}, updated)
}

// Delete убирает аккаунт вместе с его ролями.
func (a *serviceAccounts) Delete(_ context.Context, request *iam.DeleteServiceAccountRequest) (*operation.Operation, error) {
	account, err := a.find(request.ServiceAccountId)
	if err != nil {
		return nil, err
	}
	a.store.remove(account.Id)
	for folder, bindings := range a.store.bindings {
		a.store.bindings[folder] = slices.DeleteFunc(bindings, func(binding *access.AccessBinding) bool {
			return binding.GetSubject().GetId() == account.Id
		})
	}
	return a.store.done("Удалено: сервисный аккаунт "+account.Name, &iam.DeleteServiceAccountMetadata{ServiceAccountId: account.Id}, nil)
}

// folders хранит только роли. Сам каталог в эмуляторе никто не создаёт,
// поэтому подходит любой folder_id.
type folders struct {
	resourcemanager.UnimplementedFolderServiceServer
	store *store
}

func (f *folders) ListAccessBindings(_ context.Context, request *access.ListAccessBindingsRequest) (*access.ListAccessBindingsResponse, error) {
	return &access.ListAccessBindingsResponse{AccessBindings: f.store.bindings[request.ResourceId]}, nil
}

func (f *folders) UpdateAccessBindings(_ context.Context, request *access.UpdateAccessBindingsRequest) (*operation.Operation, error) {
	bindings := slices.Clone(f.store.bindings[request.ResourceId])
	event := "Роли каталога не изменились"
	for _, delta := range request.AccessBindingDeltas {
		binding := delta.AccessBinding
		index := slices.IndexFunc(bindings, func(other *access.AccessBinding) bool { return proto.Equal(other, binding) })
		switch delta.Action {
		case access.AccessBindingAction_ADD:
			subject, err := f.subjectName(binding.Subject)
			if err != nil {
				return nil, err
			}
			if index < 0 {
				bindings = append(bindings, binding)
			}
			event = "Выдана роль " + binding.RoleId + ": " + subject
		case access.AccessBindingAction_REMOVE:
			if index >= 0 {
				bindings = slices.Delete(bindings, index, index+1)
			}
			event = "Отозвана роль " + binding.RoleId
		default:
			return nil, status.Errorf(codes.InvalidArgument, "Неизвестное действие с ролью %s", binding.GetRoleId())
		}
	}
	f.store.bindings[request.ResourceId] = bindings
	return f.store.done(event, &access.UpdateAccessBindingsMetadata{ResourceId: request.ResourceId},
		&access.AccessBindingsOperationResult{EffectiveDeltas: request.AccessBindingDeltas})
}

// subjectName отвечает InvalidArgument, потому что NotFound провайдер
// показывает как ненайденный каталог.
func (f *folders) subjectName(subject *access.Subject) (string, error) {
	if subject.GetType() != "serviceAccount" {
		return subject.GetType() + " " + subject.GetId(), nil
	}
	account, err := find[*iam.ServiceAccount](f.store, subject.GetId(), "сервисный аккаунт")
	if err != nil {
		return "", status.Errorf(codes.InvalidArgument, "В эмуляторе Yandex Cloud нет сервисного аккаунта с id %q", subject.GetId())
	}
	return "сервисный аккаунт " + account.Name, nil
}
