package cloud

import (
	"strings"
	"testing"
)

func TestDependencies(t *testing.T) {
	p := newProject(t, "dependencies")
	p.apply("7 added")
	if record := p.must("state", "show", "yandex_dns_recordset.web"); !strings.Contains(record, `"203.0.113.1"`) {
		t.Errorf("в записи нет внешнего адреса сервера\n%s", record)
	}
	p.destroy("7 destroyed")
}

func TestDependencyChanges(t *testing.T) {
	const (
		changed  = "0 added, 1 changed, 0 destroyed"
		replaced = "1 added, 0 changed, 1 destroyed"
		record   = "\nresource \"yandex_dns_recordset\" \"www\" {\n  zone_id = yandex_dns_zone.zone.id\n  name    = \"www\"\n  type    = \"CNAME\"\n  ttl     = 60\n  data    = [\"web.example.com.\"]\n}\n"
		viewer   = "\nresource \"yandex_resourcemanager_folder_iam_member\" \"viewer\" {\n  folder_id = \"training-folder\"\n  role      = \"viewer\"\n  member    = \"serviceAccount:${yandex_iam_service_account.sa.id}\"\n}\n"
		last     = "resource \"yandex_iam_service_account\""
	)
	for name, test := range map[string]struct {
		was, now, there, back string
	}{
		"время жизни записи": {"ttl     = 200", "ttl     = 300\n  description = \"сайт\"", changed, changed},
		"данные записи":      {"[yandex_compute_instance.web.network_interface[0].nat_ip_address]", `["203.0.113.7", "203.0.113.8"]`, changed, changed},
		"имя записи":         {`"web.example.com."`, `"site.example.com."`, replaced, replaced},
		"описание зоны":      {"public = true", "public = true\n  description = \"сайт\"\n  labels = { env = \"x\" }", changed, changed},
		"закрытая зона":      {"public = true", "private_networks = [yandex_vpc_network.net.id]", "2 added, 0 changed, 2 destroyed", "2 added, 0 changed, 2 destroyed"},
		"короткое имя":       {last, record + last, "1 added, 0 changed, 0 destroyed", "0 added, 0 changed, 1 destroyed"},
		"аккаунт":            {`"storage"`, "\"files\"\n  description = \"файлы\"\n  labels = { env = \"x\" }", changed, changed},
		"вторая роль":        {last, viewer + last, "1 added, 0 changed, 0 destroyed", "0 added, 0 changed, 1 destroyed"},
		"замена роли":        {"storage.editor", "storage.viewer", replaced, replaced},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t, "dependencies")
			p.apply("7 added")
			p.edit(test.was, test.now)
			p.apply(test.there)
			p.edit()
			p.apply(test.back)
		})
	}
}

func TestDependencyMistakes(t *testing.T) {
	for name, test := range map[string]struct {
		was, now, message string
	}{
		"чужое имя":        {`"web.example.com."`, `"web.example.org."`, "не относится к зоне example.com."},
		"зона строкой":     {"zone_id = yandex_dns_zone.zone.id", `zone_id = "example"`, `нет ресурса (зона DNS) с id "example"`},
		"адрес с ошибкой":  {"[yandex_compute_instance.web.network_interface[0].nat_ip_address]", `["web-1"]`, `нужен адрес IPv4, а указано "web-1"`},
		"аккаунт по имени": {"${yandex_iam_service_account.sa.id}", "storage", `нет сервисного аккаунта с id "storage"`},
		"сеть зоны":        {"public = true", `private_networks = ["tfhexlet"]`, `нет ресурса (сеть) с id "tfhexlet"`},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t, "dependencies")
			p.edit(test.was, test.now)
			p.refuse(test.message)
			p.edit()
			p.apply("Apply complete!")
		})
	}
}

// Замена сервера меняет его адреса, и новые значения доходят до зависимых ресурсов.
func TestServerReplacement(t *testing.T) {
	t.Run("запись DNS", func(t *testing.T) {
		p := newProject(t, "dependencies")
		p.apply("7 added")
		p.edit("ubuntu-2204-lts", "ubuntu-2404-lts")
		p.apply("1 added, 1 changed, 1 destroyed")
		if record := p.must("state", "show", "yandex_dns_recordset.web"); !strings.Contains(record, `"203.0.113.2"`) {
			t.Errorf("в записи остался прежний адрес\n%s", record)
		}
	})
	t.Run("подсеть балансировщика", func(t *testing.T) {
		p := newProject(t, "balancer")
		p.apply("6 added")
		p.edit("10.5.0.0/24", "10.6.0.0/24", "ubuntu-2204-lts", "ubuntu-2404-lts")
		p.apply("2 added, 2 changed, 2 destroyed")
		if group := p.must("state", "show", "yandex_lb_target_group.web"); strings.Count(group, `"10.6.0.`) != 2 {
			t.Errorf("в группе остались прежние адреса\n%s", group)
		}
	})
}

func TestDuplicateRecord(t *testing.T) {
	p := newProject(t, "dependencies")
	p.apply("7 added")
	p.write("copy.tf", "resource \"yandex_dns_recordset\" \"copy\" {\n  zone_id = yandex_dns_zone.zone.id\n  name    = \"web\"\n  type    = \"A\"\n  ttl     = 60\n  data    = [\"203.0.113.9\"]\n}\n")
	p.refuse("уже есть запись A web.example.com.")
}

func TestDeletionProtection(t *testing.T) {
	p := newProject(t, "dependencies")
	p.edit("public = true", "public = true\n  deletion_protection = true")
	p.apply("7 added")
	if output, code := p.run("destroy", "-input=false", "-auto-approve"); code == 0 || !strings.Contains(output, "защита от удаления") {
		t.Fatalf("зона с защитой удалилась, код %d\n%s", code, output)
	}
}

// Сервер и зону по сюжету практики создали раньше, и конфигурация находит их по имени.
func TestFindByName(t *testing.T) {
	const found = `
data "yandex_compute_instance" "found" {
  name = "web-1"
}

data "yandex_dns_zone" "found" {
  name = "%"
}

resource "yandex_dns_recordset" "found" {
  zone_id = data.yandex_dns_zone.found.id
  name    = "app.${data.yandex_dns_zone.found.zone}"
  type    = "A"
  ttl     = 60
  data    = [data.yandex_compute_instance.found.network_interface[0].nat_ip_address]
}
`
	p := newProject(t, "dependencies")
	p.apply("7 added")
	p.write("data.tf", strings.Replace(found, "%", "example", 1))
	p.apply("1 added, 0 changed, 0 destroyed")
	p.write("data.tf", strings.Replace(found, "%", "missing", 1))
	p.refuse("not found")
}

func TestBalancer(t *testing.T) {
	p := newProject(t, "balancer")
	p.apply("6 added")
	view := p.view()
	if len(view.Balancers) != 1 {
		t.Fatalf("на странице балансировщиков: %d", len(view.Balancers))
	}
	balancer := view.Balancers[0]
	if !balancer.External || balancer.Listeners[0] != (listenerView{Address: "203.0.113.1", Port: 80, TargetPort: 80}) {
		t.Errorf("неожиданный балансировщик: %+v", balancer)
	}
	servers := map[string]bool{}
	for _, target := range balancer.Targets {
		servers[target.Name] = target.Server != ""
	}
	if !servers["web-1"] || !servers["web-2"] {
		t.Errorf("балансировщик не связан с серверами: %+v", balancer.Targets)
	}
	p.destroy("6 destroyed")
}

func TestBalancerChanges(t *testing.T) {
	const (
		changed = "0 added, 1 changed, 0 destroyed"
		second  = "\n  target {\n    subnet_id = yandex_vpc_subnet.subnet.id\n    address   = yandex_compute_instance.web[1].network_interface[0].ip_address\n  }\n"
	)
	for name, test := range map[string]struct {
		was, now string
	}{
		"убрать сервер":      {second, ""},
		"имя группы":         {"name = \"web\"\n\n  target", "name = \"site\"\n  labels = { env = \"x\" }\n\n  target"},
		"порт":               {"port = 80\n    external", "port = 8080\n    target_port = 80\n    external"},
		"проверка":           {"http_options {\n        port = 80\n        path = \"/\"\n      }", "interval = 5\n      tcp_options {\n        port = 80\n      }"},
		"путь по умолчанию":  {"        path = \"/\"\n", ""},
		"второй слушатель":   {"  attached_target_group {", "  listener {\n    name = \"https\"\n    port = 443\n    external_address_spec {}\n  }\n\n  attached_target_group {"},
		"имя балансировщика": {"name = \"web\"\n\n  listener", "name = \"site\"\n  description = \"сайт\"\n\n  listener"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t, "balancer")
			p.apply("6 added")
			p.edit(test.was, test.now)
			p.apply(changed)
			p.edit()
			p.apply(changed)
		})
	}
}

// Адрес слушателя не должен меняться, пока сам слушатель на месте.
func TestBalancerKeepsAddress(t *testing.T) {
	p := newProject(t, "balancer")
	p.apply("6 added")
	p.edit("port = 80\n    external", "port = 8080\n    external")
	p.apply("0 added, 1 changed")
	if balancer := p.must("state", "show", "yandex_lb_network_load_balancer.web"); !strings.Contains(balancer, `"203.0.113.1"`) {
		t.Errorf("адрес слушателя сменился\n%s", balancer)
	}
}

func TestInternalBalancer(t *testing.T) {
	p := newProject(t, "balancer")
	p.edit("name = \"web\"\n\n  listener", "name = \"web\"\n  type = \"internal\"\n\n  listener",
		"external_address_spec {", "internal_address_spec {\n      subnet_id = yandex_vpc_subnet.subnet.id")
	p.apply("6 added")
	if balancer := p.must("state", "show", "yandex_lb_network_load_balancer.web"); !strings.Contains(balancer, `"10.5.0.5"`) {
		t.Errorf("слушатель занял неожиданный адрес\n%s", balancer)
	}
	p.destroy("6 destroyed")
}

func TestBalancerMistakes(t *testing.T) {
	for name, test := range map[string]struct {
		was, now, message string
	}{
		"группа строкой":  {"target_group_id = yandex_lb_target_group.web.id", `target_group_id = "web"`, `нет ресурса (целевая группа) с id "web"`},
		"чужой адрес":     {"yandex_compute_instance.web[0].network_interface[0].ip_address", `"192.168.0.1"`, "Адрес 192.168.0.1 не входит в подсеть stand"},
		"без адреса":      {"    external_address_spec {\n      ip_version = \"ipv4\"\n    }\n", "", "У слушателя http нет блока external_address_spec"},
		"не тот адрес":    {"external_address_spec {", "internal_address_spec {\n      subnet_id = yandex_vpc_subnet.subnet.id", "У слушателя http нет блока external_address_spec"},
		"проверка пустая": {"      http_options {\n        port = 80\n        path = \"/\"\n      }\n", "", "У проверки http нет блока http_options или tcp_options"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t, "balancer")
			p.edit(test.was, test.now)
			p.refuse(test.message)
			p.edit()
			p.apply("Apply complete!")
		})
	}
}
