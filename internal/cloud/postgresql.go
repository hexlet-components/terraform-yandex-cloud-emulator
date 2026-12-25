package cloud

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/yandex-cloud/go-genproto/yandex/cloud/mdb/postgresql/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/operation"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/vpc/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// databaseServer это содержимое кластера, у которого в API нет своих id.
type databaseServer struct {
	hosts     []*postgresql.Host
	users     []*postgresql.User
	databases []*postgresql.Database
}

type clusters struct {
	postgresql.UnimplementedClusterServiceServer
	store *store
}

func findCluster(s *store, id string) (*postgresql.Cluster, *databaseServer, error) {
	cluster, err := find[*postgresql.Cluster](s, id, "кластер PostgreSQL")
	if err != nil {
		return nil, nil, err
	}
	return cluster, s.databases[id], nil
}

func (c *clusters) Get(_ context.Context, request *postgresql.GetClusterRequest) (*postgresql.Cluster, error) {
	cluster, _, err := findCluster(c.store, request.ClusterId)
	return cluster, err
}

// List нужен источнику данных: он ищет кластер фильтром вида name = "pgcluster".
func (c *clusters) List(_ context.Context, request *postgresql.ListClustersRequest) (*postgresql.ListClustersResponse, error) {
	name, filtered := "", request.Filter != ""
	if filtered {
		field, value, _ := strings.Cut(request.Filter, "=")
		if strings.TrimSpace(field) != "name" {
			return nil, status.Errorf(codes.Unimplemented, "Эмулятор Yandex Cloud не понимает фильтр %s", request.Filter)
		}
		name = strings.Trim(strings.TrimSpace(value), `"'`)
	}
	response := &postgresql.ListClustersResponse{}
	for _, cluster := range list[*postgresql.Cluster](c.store) {
		if cluster.FolderId == request.FolderId && (!filtered || cluster.Name == name) {
			response.Clusters = append(response.Clusters, cluster)
		}
	}
	return response, nil
}

func (c *clusters) Create(_ context.Context, request *postgresql.CreateClusterRequest) (*operation.Operation, error) {
	if len(request.UserSpecs) > 0 || len(request.DatabaseSpecs) > 0 {
		return nil, status.Error(codes.InvalidArgument,
			"Эмулятор Yandex Cloud не создаёт пользователей и базы внутри кластера, опишите их ресурсами yandex_mdb_postgresql_user и yandex_mdb_postgresql_database")
	}
	if len(request.HostSpecs) == 0 {
		return nil, status.Error(codes.InvalidArgument, "Кластеру PostgreSQL нужен хотя бы один хост")
	}
	if _, err := find[*vpc.Network](c.store, request.NetworkId, "сеть"); err != nil {
		return nil, err
	}
	if err := checkName[*postgresql.Cluster](c.store, request.Name, "", "кластер PostgreSQL"); err != nil {
		return nil, err
	}
	config, err := clusterConfig(request.ConfigSpec)
	if err != nil {
		return nil, err
	}
	cluster := &postgresql.Cluster{
		Id:        newID("c9q"),
		CreatedAt: timestamppb.Now(),
		Config:    config,
		Health:    postgresql.Cluster_ALIVE,
		Status:    postgresql.Cluster_RUNNING,
	}
	copySame(cluster, request)
	server := &databaseServer{}
	if err := c.addHosts(cluster, server, request.HostSpecs); err != nil {
		return nil, err
	}
	c.store.put(cluster)
	c.store.databases[cluster.Id] = server
	return c.store.done("Создано: кластер PostgreSQL "+cluster.Name, &postgresql.CreateClusterMetadata{ClusterId: cluster.Id}, cluster)
}

func (c *clusters) Update(_ context.Context, request *postgresql.UpdateClusterRequest) (*operation.Operation, error) {
	cluster, server, err := findCluster(c.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	desired := &postgresql.Cluster{}
	copySame(desired, request)
	var paths []string
	for _, path := range request.GetUpdateMask().GetPaths() {
		paths = append(paths, clusterPath(path))
	}
	if slices.ContainsFunc(paths, func(path string) bool { return path == "config" || strings.HasPrefix(path, "config.") }) {
		if desired.Config, err = clusterConfig(request.ConfigSpec); err != nil {
			return nil, err
		}
	}
	// Настройки лежат в поле своей версии, поэтому новая версия меняет их целиком.
	if slices.Contains(paths, "config.version") {
		settings := "config.postgresql_config_" + versionSuffix(desired.Config.Version)
		paths = slices.DeleteFunc(paths, func(path string) bool { return strings.HasPrefix(path, settings+".") })
		paths = append(paths, settings)
	}
	updated, err := applyMask(cluster, desired, paths)
	if err != nil {
		return nil, err
	}
	if err := checkName[*postgresql.Cluster](c.store, updated.Name, updated.Id, "кластер PostgreSQL"); err != nil {
		return nil, err
	}
	for _, host := range server.hosts {
		host.Resources = updated.Config.Resources
	}
	c.store.put(updated)
	return c.store.done("Изменено: кластер PostgreSQL "+updated.Name, &postgresql.UpdateClusterMetadata{ClusterId: updated.Id}, updated)
}

func (c *clusters) Delete(_ context.Context, request *postgresql.DeleteClusterRequest) (*operation.Operation, error) {
	cluster, _, err := findCluster(c.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	if cluster.DeletionProtection {
		return nil, status.Errorf(codes.FailedPrecondition, "Кластер %s защищён от удаления, сначала снимите deletion_protection", cluster.Name)
	}
	c.store.remove(cluster.Id)
	delete(c.store.databases, cluster.Id)
	return c.store.done("Удалено: кластер PostgreSQL "+cluster.Name, &postgresql.DeleteClusterMetadata{ClusterId: cluster.Id}, nil)
}

func (c *clusters) ListHosts(_ context.Context, request *postgresql.ListClusterHostsRequest) (*postgresql.ListClusterHostsResponse, error) {
	_, server, err := findCluster(c.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	return &postgresql.ListClusterHostsResponse{Hosts: server.hosts}, nil
}

func (c *clusters) AddHosts(_ context.Context, request *postgresql.AddClusterHostsRequest) (*operation.Operation, error) {
	cluster, server, err := findCluster(c.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	if err := c.addHosts(cluster, server, request.HostSpecs); err != nil {
		return nil, err
	}
	return c.store.done("Добавлен хост: кластер PostgreSQL "+cluster.Name, &postgresql.AddClusterHostsMetadata{ClusterId: cluster.Id}, nil)
}

func (c *clusters) DeleteHosts(_ context.Context, request *postgresql.DeleteClusterHostsRequest) (*operation.Operation, error) {
	cluster, server, err := findCluster(c.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	left := slices.DeleteFunc(slices.Clone(server.hosts), func(host *postgresql.Host) bool {
		return slices.Contains(request.HostNames, host.Name)
	})
	if len(left) == 0 {
		return nil, status.Error(codes.FailedPrecondition, "В кластере PostgreSQL должен остаться хотя бы один хост")
	}
	server.hosts = left
	electMaster(server)
	metadata := &postgresql.DeleteClusterHostsMetadata{ClusterId: cluster.Id, HostNames: request.HostNames}
	return c.store.done("Удалён хост: кластер PostgreSQL "+cluster.Name, metadata, nil)
}

func (c *clusters) UpdateHosts(_ context.Context, request *postgresql.UpdateClusterHostsRequest) (*operation.Operation, error) {
	cluster, server, err := findCluster(c.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	hosts := slices.Clone(server.hosts)
	metadata := &postgresql.UpdateClusterHostsMetadata{ClusterId: cluster.Id}
	for _, spec := range request.UpdateHostSpecs {
		index := slices.IndexFunc(hosts, func(host *postgresql.Host) bool { return host.Name == spec.HostName })
		if index < 0 {
			return nil, status.Errorf(codes.NotFound, "В кластере %s нет хоста %s", cluster.Name, spec.HostName)
		}
		desired := &postgresql.Host{}
		copySame(desired, spec)
		if hosts[index], err = applyMask(hosts[index], desired, spec.GetUpdateMask().GetPaths()); err != nil {
			return nil, err
		}
		metadata.HostNames = append(metadata.HostNames, spec.HostName)
	}
	server.hosts = hosts
	return c.store.done("Изменён хост: кластер PostgreSQL "+cluster.Name, metadata, nil)
}

func (c *clusters) addHosts(cluster *postgresql.Cluster, server *databaseServer, specs []*postgresql.HostSpec) error {
	var hosts []*postgresql.Host
	for _, spec := range specs {
		subnet, err := find[*vpc.Subnet](c.store, spec.SubnetId, "подсеть")
		if err != nil {
			return err
		}
		if subnet.NetworkId != cluster.NetworkId {
			return status.Errorf(codes.InvalidArgument, "Подсеть %s не входит в сеть кластера", subnet.Name)
		}
		if subnet.ZoneId != spec.ZoneId {
			return status.Errorf(codes.InvalidArgument, "Хост просит зону %s, а подсеть %s находится в зоне %s", spec.ZoneId, subnet.Name, subnet.ZoneId)
		}
		host := &postgresql.Host{
			Name:      hostName(spec.ZoneId),
			ClusterId: cluster.Id,
			Resources: cluster.Config.Resources,
			Role:      postgresql.Host_REPLICA,
			Health:    postgresql.Host_ALIVE,
		}
		copySame(host, spec)
		hosts = append(hosts, host)
	}
	server.hosts = append(server.hosts, hosts...)
	electMaster(server)
	return nil
}

func electMaster(server *databaseServer) {
	for _, host := range server.hosts {
		if host.Role == postgresql.Host_MASTER {
			return
		}
	}
	server.hosts[0].Role = postgresql.Host_MASTER
}

// hostName превращает зону ru-central1-a в адрес rc1a-….mdb.yandexcloud.net.
func hostName(zone string) string {
	short := strings.NewReplacer("ru-central", "rc", "-", "").Replace(zone)
	return short + "-" + newID("")[:16] + ".mdb.yandexcloud.net"
}

// clusterPath переводит путь поля из запроса на изменение в путь внутри кластера.
func clusterPath(path string) string {
	rest, ok := strings.CutPrefix(path, "config_spec")
	if !ok {
		return path
	}
	if settings, ok := strings.CutPrefix(rest, ".postgresql_config_"); ok {
		version, setting, _ := strings.Cut(settings, ".")
		return "config.postgresql_config_" + version + ".user_config." + setting
	}
	return "config" + rest
}

func versionSuffix(version string) string {
	return strings.ReplaceAll(version, "-", "_")
}

// clusterConfig собирает настройки кластера из запроса. Облако хранит настройки
// PostgreSQL тремя наборами: заданные, действующие и по умолчанию.
func clusterConfig(spec *postgresql.ConfigSpec) (*postgresql.ClusterConfig, error) {
	config := &postgresql.ClusterConfig{}
	copySame(config, spec)
	name := protoreflect.Name("postgresql_config_" + versionSuffix(spec.GetVersion()))
	field := config.ProtoReflect().Descriptor().Fields().ByName(name)
	if spec.GetVersion() == "" || field == nil {
		return nil, status.Errorf(codes.InvalidArgument, "В эмуляторе Yandex Cloud нет PostgreSQL версии %q", spec.GetVersion())
	}
	set := config.ProtoReflect().Mutable(field).Message()
	given := spec.ProtoReflect().Get(spec.ProtoReflect().Descriptor().Fields().ByName(name)).Message()
	for _, part := range []protoreflect.Name{"user_config", "effective_config"} {
		target := set.Mutable(set.Descriptor().Fields().ByName(part)).Message()
		if given.IsValid() {
			proto.Merge(target.Interface(), given.Interface())
		}
		// Облако отвечает уже выбранным способом шифрования. На пустое значение
		// провайдер предлагает правку в каждом plan.
		encryption := target.Descriptor().Fields().ByName("password_encryption")
		if !target.Has(encryption) {
			target.Set(encryption, protoreflect.ValueOfEnum(defaultEncryption(spec.Version).Number()))
		}
	}
	set.Mutable(set.Descriptor().Fields().ByName("default_config"))
	return config, nil
}

// defaultEncryption повторяет значения по умолчанию из провайдера: SCRAM начиная с
// версии 17, раньше MD5. Номера в настройках кластера и у пользователя совпадают.
func defaultEncryption(version string) postgresql.UserPasswordEncryption {
	major, _, _ := strings.Cut(version, "-")
	if number, err := strconv.Atoi(major); err == nil && number >= 17 {
		return postgresql.UserPasswordEncryption_USER_PASSWORD_ENCRYPTION_SCRAM_SHA_256
	}
	return postgresql.UserPasswordEncryption_USER_PASSWORD_ENCRYPTION_MD5
}

type users struct {
	postgresql.UnimplementedUserServiceServer
	store *store
}

func (s *databaseServer) user(name string) (int, error) {
	index := slices.IndexFunc(s.users, func(user *postgresql.User) bool { return user.Name == name })
	if index < 0 {
		return index, status.Errorf(codes.NotFound, "В кластере PostgreSQL нет пользователя %s", name)
	}
	return index, nil
}

func (s *databaseServer) database(name string) (int, error) {
	index := slices.IndexFunc(s.databases, func(database *postgresql.Database) bool { return database.Name == name })
	if index < 0 {
		return index, status.Errorf(codes.NotFound, "В кластере PostgreSQL нет базы данных %s", name)
	}
	return index, nil
}

// view добавляет владельцу права на его базы, облако показывает их так же.
func (s *databaseServer) view(user *postgresql.User) *postgresql.User {
	shown := proto.Clone(user).(*postgresql.User)
	for _, database := range s.databases {
		if database.Owner == user.Name && !hasPermission(user, database.Name) {
			shown.Permissions = append(shown.Permissions, &postgresql.Permission{DatabaseName: database.Name})
		}
	}
	return shown
}

func hasPermission(user *postgresql.User, database string) bool {
	return slices.ContainsFunc(user.Permissions, func(permission *postgresql.Permission) bool {
		return permission.DatabaseName == database
	})
}

func (s *databaseServer) checkPermissions(user *postgresql.User) error {
	for _, permission := range user.Permissions {
		if _, err := s.database(permission.DatabaseName); err != nil {
			return err
		}
	}
	return nil
}

func checkPassword(password string) error {
	if length := len([]rune(password)); length < 8 || length > 128 {
		return status.Error(codes.InvalidArgument, "Пароль пользователя PostgreSQL должен быть длиной от 8 до 128 символов")
	}
	return nil
}

func (u *users) Get(_ context.Context, request *postgresql.GetUserRequest) (*postgresql.User, error) {
	_, server, err := findCluster(u.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	index, err := server.user(request.UserName)
	if err != nil {
		return nil, err
	}
	return server.view(server.users[index]), nil
}

func (u *users) List(_ context.Context, request *postgresql.ListUsersRequest) (*postgresql.ListUsersResponse, error) {
	_, server, err := findCluster(u.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	response := &postgresql.ListUsersResponse{}
	for _, user := range server.users {
		response.Users = append(response.Users, server.view(user))
	}
	return response, nil
}

func (u *users) Create(_ context.Context, request *postgresql.CreateUserRequest) (*operation.Operation, error) {
	cluster, server, err := findCluster(u.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	spec := request.UserSpec
	if _, err := server.user(spec.GetName()); err == nil {
		return nil, status.Errorf(codes.AlreadyExists, "В кластере %s уже есть пользователь %s", cluster.Name, spec.GetName())
	}
	if !spec.GetGeneratePassword().GetValue() && spec.GetAuthMethod() != postgresql.AuthMethod_AUTH_METHOD_IAM {
		if err := checkPassword(spec.GetPassword()); err != nil {
			return nil, err
		}
	}
	user := &postgresql.User{
		ClusterId: cluster.Id,
		ConnLimit: 50,
		Login:     wrapperspb.Bool(true),
		Settings:  &postgresql.UserSettings{},

		UserPasswordEncryption: defaultEncryption(cluster.Config.Version),
	}
	copySame(user, spec)
	if limit := spec.GetConnLimit(); limit != nil {
		user.ConnLimit = limit.Value
	}
	if err := server.checkPermissions(user); err != nil {
		return nil, err
	}
	server.users = append(server.users, user)
	metadata := &postgresql.CreateUserMetadata{ClusterId: cluster.Id, UserName: user.Name}
	return u.store.done("Создано: пользователь PostgreSQL "+user.Name, metadata, server.view(user))
}

func (u *users) Update(_ context.Context, request *postgresql.UpdateUserRequest) (*operation.Operation, error) {
	cluster, server, err := findCluster(u.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	index, err := server.user(request.UserName)
	if err != nil {
		return nil, err
	}
	// Пароль облако не отдаёт и не хранит, поэтому он только проверяется.
	paths := slices.Clone(request.GetUpdateMask().GetPaths())
	if slices.Contains(paths, "password") {
		if err := checkPassword(request.Password); err != nil {
			return nil, err
		}
		paths = slices.DeleteFunc(paths, func(path string) bool { return path == "password" })
	}
	desired := &postgresql.User{}
	copySame(desired, request)
	updated, err := applyMask(server.users[index], desired, paths)
	if err != nil {
		return nil, err
	}
	if err := server.checkPermissions(updated); err != nil {
		return nil, err
	}
	// Право владельца следует из базы. Сохранённое, оно пережило бы смену владельца.
	updated.Permissions = slices.DeleteFunc(slices.Clone(updated.Permissions), func(permission *postgresql.Permission) bool {
		position, _ := server.database(permission.DatabaseName)
		return server.databases[position].Owner == updated.Name && !hasPermission(server.users[index], permission.DatabaseName)
	})
	server.users[index] = updated
	metadata := &postgresql.UpdateUserMetadata{ClusterId: cluster.Id, UserName: updated.Name}
	return u.store.done("Изменено: пользователь PostgreSQL "+updated.Name, metadata, server.view(updated))
}

func (u *users) Delete(_ context.Context, request *postgresql.DeleteUserRequest) (*operation.Operation, error) {
	cluster, server, err := findCluster(u.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	index, err := server.user(request.UserName)
	if err != nil {
		return nil, err
	}
	for _, database := range server.databases {
		if database.Owner == request.UserName {
			return nil, status.Errorf(codes.FailedPrecondition, "Пользователя %s нельзя удалить, он владеет базой данных %s", request.UserName, database.Name)
		}
	}
	server.users = slices.Delete(server.users, index, index+1)
	metadata := &postgresql.DeleteUserMetadata{ClusterId: cluster.Id, UserName: request.UserName}
	return u.store.done("Удалено: пользователь PostgreSQL "+request.UserName, metadata, nil)
}

type databases struct {
	postgresql.UnimplementedDatabaseServiceServer
	store *store
}

func (d *databases) Get(_ context.Context, request *postgresql.GetDatabaseRequest) (*postgresql.Database, error) {
	_, server, err := findCluster(d.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	index, err := server.database(request.DatabaseName)
	if err != nil {
		return nil, err
	}
	return server.databases[index], nil
}

func (d *databases) List(_ context.Context, request *postgresql.ListDatabasesRequest) (*postgresql.ListDatabasesResponse, error) {
	_, server, err := findCluster(d.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	return &postgresql.ListDatabasesResponse{Databases: server.databases}, nil
}

func (d *databases) Create(_ context.Context, request *postgresql.CreateDatabaseRequest) (*operation.Operation, error) {
	cluster, server, err := findCluster(d.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	spec := request.DatabaseSpec
	if _, err := server.database(spec.GetName()); err == nil {
		return nil, status.Errorf(codes.AlreadyExists, "В кластере %s уже есть база данных %s", cluster.Name, spec.GetName())
	}
	if _, err := server.user(spec.GetOwner()); err != nil {
		return nil, err
	}
	database := &postgresql.Database{ClusterId: cluster.Id, LcCollate: "C", LcCtype: "C"}
	copySame(database, spec)
	server.databases = append(server.databases, database)
	metadata := &postgresql.CreateDatabaseMetadata{ClusterId: cluster.Id, DatabaseName: database.Name}
	return d.store.done("Создано: база данных "+database.Name, metadata, database)
}

func (d *databases) Update(_ context.Context, request *postgresql.UpdateDatabaseRequest) (*operation.Operation, error) {
	cluster, server, err := findCluster(d.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	index, err := server.database(request.DatabaseName)
	if err != nil {
		return nil, err
	}
	desired := &postgresql.Database{Name: request.NewDatabaseName}
	copySame(desired, request)
	var paths []string
	for _, path := range request.GetUpdateMask().GetPaths() {
		switch path {
		case "cluster_id", "database_name":
			// Провайдер присылает в маске и адрес самой базы, менять здесь нечего.
		case "new_database_name":
			if request.NewDatabaseName != "" {
				paths = append(paths, "name")
			}
		default:
			paths = append(paths, path)
		}
	}
	updated, err := applyMask(server.databases[index], desired, paths)
	if err != nil {
		return nil, err
	}
	if other, err := server.database(updated.Name); err == nil && other != index {
		return nil, status.Errorf(codes.AlreadyExists, "В кластере %s уже есть база данных %s", cluster.Name, updated.Name)
	}
	if _, err := server.user(updated.Owner); err != nil {
		return nil, err
	}
	server.databases[index] = updated
	metadata := &postgresql.UpdateDatabaseMetadata{ClusterId: cluster.Id, DatabaseName: updated.Name}
	return d.store.done("Изменено: база данных "+updated.Name, metadata, updated)
}

func (d *databases) Delete(_ context.Context, request *postgresql.DeleteDatabaseRequest) (*operation.Operation, error) {
	cluster, server, err := findCluster(d.store, request.ClusterId)
	if err != nil {
		return nil, err
	}
	index, err := server.database(request.DatabaseName)
	if err != nil {
		return nil, err
	}
	server.databases = slices.Delete(server.databases, index, index+1)
	for _, user := range server.users {
		user.Permissions = slices.DeleteFunc(user.Permissions, func(permission *postgresql.Permission) bool {
			return permission.DatabaseName == request.DatabaseName
		})
	}
	metadata := &postgresql.DeleteDatabaseMetadata{ClusterId: cluster.Id, DatabaseName: request.DatabaseName}
	return d.store.done("Удалено: база данных "+request.DatabaseName, metadata, nil)
}
