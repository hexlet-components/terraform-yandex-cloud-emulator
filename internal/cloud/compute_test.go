package cloud

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func (p *project) view() cloudView {
	p.t.Helper()
	recorder := httptest.NewRecorder()
	p.console.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/cloud", nil))
	var result cloudView
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		p.t.Fatal(err)
	}
	return result
}

func TestServers(t *testing.T) {
	p := newProject(t, "server")
	p.apply("6 added")

	subnets := p.view().Networks[0].Subnets
	if len(subnets) != 2 {
		t.Fatalf("на странице подсетей: %d", len(subnets))
	}
	servers := map[string]serverView{}
	for _, subnet := range subnets {
		for _, server := range subnet.Servers {
			servers[subnet.Name+"/"+server.Name] = server
		}
	}
	if web := servers["public/web"]; web.Internal != "10.5.1.3" || web.External == "" || web.Image != "ubuntu-2204-lts" {
		t.Errorf("неожиданный сервер web: %+v", web)
	}
	if worker := servers["private/worker"]; worker.Internal != "10.5.2.3" || worker.External != "" || worker.Disk != 10 {
		t.Errorf("неожиданный сервер worker: %+v", worker)
	}

	p.destroy("6 destroyed")
	if view := p.view(); len(view.Networks)+len(view.Disks) != 0 {
		t.Errorf("после destroy остались ресурсы: %+v", view)
	}
}

// После каждой правки повторный plan пуст, это проверяет apply.
func TestServerChanges(t *testing.T) {
	const changed = "0 added, 1 changed, 0 destroyed"
	for name, test := range map[string]struct {
		was, now, summary string
	}{
		"имя":            {`= "web"`, `= "site"`, changed},
		"ядра":           {"cores  = 2", "cores  = 4", changed},
		"внешний адрес":  {"nat       = true", "nat       = false", changed},
		"метки":          {"resources {", "labels = { env = \"x\" }\n  description = \"сайт\"\n  resources {", changed},
		"метаданные":     {`"ubuntu:key"`, `"ubuntu:other"`, changed},
		"диапазон":       {"10.5.2.0/24", "10.6.2.0/24", changed},
		"имя сети":       {`"stand"`, `"shop"`, changed},
		"размер диска":   {"size     = 10", "size     = 20", changed},
		"замена сервера": {"network-ssd", "network-hdd", "2 added, 0 changed, 2 destroyed"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t, "server")
			p.apply("6 added")
			p.edit(test.was, test.now)
			p.apply(test.summary)
			p.edit()
			if name != "размер диска" {
				p.apply("Apply complete!")
			}
		})
	}
}

// Провайдер сам ждёт 15 секунд между отключением от старой подсети и новой.
func TestServerMoves(t *testing.T) {
	p := newProject(t, "server")
	p.apply("6 added")
	p.edit("yandex_vpc_subnet.public.id", "yandex_vpc_subnet.private.id")
	p.apply("0 added, 1 changed")
	if servers := p.view().Networks[0].Subnets; len(servers[0].Servers)+len(servers[1].Servers) != 2 {
		t.Errorf("серверы потерялись: %+v", servers)
	}
}

func TestServerMistakes(t *testing.T) {
	for name, test := range map[string]struct {
		was, now, message string
		// restart значит, что исправленная конфигурация не ложится на уже
		// созданные ресурсы, в настоящем облаке тоже
		restart bool
	}{
		"подсеть строкой":  {"subnet_id = yandex_vpc_subnet.public.id", `subnet_id = "public"`, `нет ресурса (подсеть) с id "public"`, false},
		"образ":            {"image_id = data.yandex_compute_image.ubuntu.id", `image_id = "fd8unknown"`, `нет образа с id "fd8unknown"`, false},
		"семейство образа": {"ubuntu-2204-lts", "ubuntu-1604-lts", "нет образа семейства", false},
		"имя занято":       {`= "worker"`, `= "web"`, "уже есть сервер с именем web", true},
		"зона диска":       {`name     = "data"`, "name     = \"data\"\n  zone     = \"ru-central1-b\"", "находится в зоне ru-central1-b", true},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t, "server")
			p.edit(test.was, test.now)
			p.refuse(test.message)
			p.edit()
			if test.restart {
				p.destroy("Destroy complete!")
			}
			p.apply("Apply complete!")
		})
	}
}

func TestUnsupportedResource(t *testing.T) {
	p := newProject(t, "server")
	p.write("address.tf", "resource \"yandex_vpc_address\" \"a\" {\n  external_ipv4_address {\n    zone_id = \"ru-central1-a\"\n  }\n}\n")
	p.refuse("не поддерживает AddressService.Create")
}

func TestServerImport(t *testing.T) {
	p := newProject(t, "server")
	p.apply("6 added")
	id := p.view().Networks[0].ID
	p.must("state", "rm", "yandex_vpc_network.net")
	p.write("import.tf", "import {\n  to = yandex_vpc_network.net\n  id = \""+id+"\"\n}\n")
	p.apply("1 imported, 0 added, 0 changed")
}
