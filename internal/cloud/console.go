package cloud

import (
	_ "embed"
	"encoding/json"
	"log"
	"net/http"
	"slices"

	"github.com/yandex-cloud/go-genproto/yandex/cloud/compute/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/mdb/postgresql/v1"
	"github.com/yandex-cloud/go-genproto/yandex/cloud/vpc/v1"
)

//go:embed console.html
var consolePage []byte

type networkView struct {
	ID      string       `json:"id"`
	Name    string       `json:"name"`
	Subnets []subnetView `json:"subnets"`
}

type subnetView struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Zone      string         `json:"zone"`
	CIDR      []string       `json:"cidr"`
	Servers   []serverView   `json:"servers"`
	Databases []databaseView `json:"databases"`
}

type serverView struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Running  bool    `json:"running"`
	Cores    int64   `json:"cores"`
	Memory   float64 `json:"memory"`
	Disk     int64   `json:"disk"`
	Image    string  `json:"image"`
	Internal string  `json:"internal"`
	External string  `json:"external"`
}

type databaseView struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Version   string   `json:"version"`
	Host      string   `json:"host"`
	Public    bool     `json:"public"`
	Databases []string `json:"databases"`
}

type cloudView struct {
	Networks []networkView `json:"networks"`
	Disks    []string      `json:"disks"`
	Events   []event       `json:"events"`
}

func newConsole(s *store) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if _, err := w.Write(consolePage); err != nil {
			log.Printf("отдать страницу: %v", err)
		}
	})
	mux.HandleFunc("GET /api/cloud", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err := json.NewEncoder(w).Encode(s.view()); err != nil {
			log.Printf("отдать ресурсы: %v", err)
		}
	})
	return mux
}

// view собирает вложенную картину облака. Пустые списки остаются списками,
// чтобы страница не проверяла каждый из них на null.
func (s *store) view() cloudView {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := cloudView{Networks: []networkView{}, Disks: []string{}, Events: slices.Clone(s.events)}
	slices.Reverse(result.Events)
	if result.Events == nil {
		result.Events = []event{}
	}
	for _, network := range list[*vpc.Network](s) {
		item := networkView{ID: network.Id, Name: network.Name, Subnets: []subnetView{}}
		for _, subnet := range list[*vpc.Subnet](s) {
			if subnet.NetworkId == network.Id {
				item.Subnets = append(item.Subnets, s.subnetView(subnet))
			}
		}
		result.Networks = append(result.Networks, item)
	}
	for _, disk := range list[*compute.Disk](s) {
		if s.diskOwner(disk.Id) == nil {
			result.Disks = append(result.Disks, title(disk))
		}
	}
	return result
}

func (s *store) subnetView(subnet *vpc.Subnet) subnetView {
	result := subnetView{
		ID: subnet.Id, Name: subnet.Name, Zone: subnet.ZoneId, CIDR: subnet.V4CidrBlocks,
		Servers: []serverView{}, Databases: []databaseView{},
	}
	for _, instance := range list[*compute.Instance](s) {
		for _, networkInterface := range instance.NetworkInterfaces {
			if networkInterface.SubnetId == subnet.Id {
				result.Servers = append(result.Servers, s.serverView(instance, networkInterface))
			}
		}
	}
	for _, cluster := range list[*postgresql.Cluster](s) {
		server := s.databases[cluster.Id]
		if server == nil {
			continue
		}
		names := []string{}
		for _, database := range server.databases {
			names = append(names, database.Name)
		}
		for _, host := range server.hosts {
			if host.SubnetId == subnet.Id {
				result.Databases = append(result.Databases, databaseView{
					ID: cluster.Id, Name: cluster.Name, Version: cluster.GetConfig().GetVersion(),
					Host: host.Name, Public: host.AssignPublicIp, Databases: names,
				})
			}
		}
	}
	return result
}

func (s *store) serverView(instance *compute.Instance, networkInterface *compute.NetworkInterface) serverView {
	result := serverView{
		ID: instance.Id, Name: instance.Name, Running: instance.Status == compute.Instance_RUNNING,
		Cores: instance.GetResources().GetCores(), Memory: float64(instance.GetResources().GetMemory()) / gibibyte,
		Internal: networkInterface.GetPrimaryV4Address().GetAddress(),
		External: networkInterface.GetPrimaryV4Address().GetOneToOneNat().GetAddress(),
	}
	if disk, err := find[*compute.Disk](s, instance.GetBootDisk().GetDiskId(), "диск"); err == nil {
		result.Disk = disk.Size / gibibyte
		if image, err := findImage(disk.GetSourceImageId()); err == nil {
			result.Image = image.Family
		}
	}
	return result
}
