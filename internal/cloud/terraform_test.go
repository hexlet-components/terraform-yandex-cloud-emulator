package cloud

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/credentials"
)

// project это каталог Terraform, который смотрит в собственное облако.
type project struct {
	t    *testing.T
	dir  string
	env  []string
	main string
	// console это страница того же облака
	console http.Handler
}

// newProject поднимает облако и готовит настоящего провайдера. Провайдеры лежат в
// каталоге из TERRAFORM_MIRROR, без него проверка пропускается.
func newProject(t *testing.T, name string) *project {
	t.Helper()
	mirror := os.Getenv("TERRAFORM_MIRROR")
	if mirror == "" {
		t.Skip("TERRAFORM_MIRROR не задан")
	}
	t.Parallel()
	p := &project{t: t, dir: t.TempDir()}

	certificate, authority := newCertificate(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server, console := NewServer(listener.Addr().String(), credentials.NewServerTLSFromCert(&certificate))
	go func() {
		if err := server.Serve(listener); err != nil {
			t.Errorf("сервер остановился: %v", err)
		}
	}()
	t.Cleanup(server.Stop)
	p.console = console

	p.write("ca.pem", authority)
	p.write("terraform.tfrc", fmt.Sprintf("provider_installation {\n  filesystem_mirror {\n    path = %q\n  }\n}\n", mirror))
	p.write("provider.tf", read(t, "testdata/provider.tf"))
	p.main = read(t, filepath.Join("testdata", name, "main.tf"))
	p.write("main.tf", p.main)
	p.env = append(os.Environ(),
		"TF_CLI_CONFIG_FILE="+filepath.Join(p.dir, "terraform.tfrc"),
		"SSL_CERT_FILE="+filepath.Join(p.dir, "ca.pem"),
		"TF_VAR_endpoint="+listener.Addr().String(),
		"TF_CLI_ARGS=-no-color", "CHECKPOINT_DISABLE=1", "TF_IN_AUTOMATION=1",
	)
	// Модуль скачивается с GitHub, поэтому init работает с системными сертификатами.
	initEnv := p.env
	p.env = append(os.Environ(), "TF_CLI_CONFIG_FILE="+filepath.Join(p.dir, "terraform.tfrc"), "CHECKPOINT_DISABLE=1")
	p.must("init", "-input=false")
	p.env = initEnv
	return p
}

func newCertificate(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	authority := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, string(authority)
}

func read(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func (p *project) write(name, content string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.dir, name), []byte(content), 0o600); err != nil {
		p.t.Fatal(err)
	}
}

func (p *project) run(args ...string) (string, int) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.t.Context(), 2*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "terraform", args...)
	command.Dir, command.Env = p.dir, p.env
	output, err := command.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		p.t.Fatal(err)
	}
	return string(output), command.ProcessState.ExitCode()
}

func (p *project) must(args ...string) string {
	p.t.Helper()
	output, code := p.run(args...)
	if code != 0 {
		p.t.Fatalf("terraform %s: код %d\n%s", args[0], code, output)
	}
	return output
}

// edit возвращает исходный main.tf и вносит замены парами «было, стало».
func (p *project) edit(pairs ...string) {
	p.t.Helper()
	content := p.main
	for i := 0; i < len(pairs); i += 2 {
		if !strings.Contains(content, pairs[i]) {
			p.t.Fatalf("в main.tf нет %q", pairs[i])
		}
		content = strings.Replace(content, pairs[i], pairs[i+1], 1)
	}
	p.write("main.tf", content)
}

// apply применяет конфигурацию и требует, чтобы повторный plan не нашёл изменений.
func (p *project) apply(summary string) {
	p.t.Helper()
	output := p.must("apply", "-input=false", "-auto-approve")
	if !strings.Contains(output, summary) {
		p.t.Fatalf("ожидалось %q\n%s", summary, output)
	}
	if output, code := p.run("plan", "-input=false", "-detailed-exitcode"); code != 0 {
		p.t.Fatalf("после apply plan снова находит изменения, код %d\n%s", code, output)
	}
}

func (p *project) refuse(message string) {
	p.t.Helper()
	output, code := p.run("apply", "-input=false", "-auto-approve")
	if code == 0 || !strings.Contains(strings.Join(strings.Fields(output), " "), message) {
		p.t.Fatalf("ожидалась ошибка %q, код %d\n%s", message, code, output)
	}
}

func (p *project) destroy(summary string) {
	p.t.Helper()
	if output := p.must("destroy", "-input=false", "-auto-approve"); !strings.Contains(output, summary) {
		p.t.Fatalf("ожидалось %q\n%s", summary, output)
	}
}

func TestLesson(t *testing.T) {
	p := newProject(t, "lesson")
	p.apply("5 added, 0 changed, 0 destroyed")
	p.destroy("5 destroyed")
}

func TestModule(t *testing.T) {
	p := newProject(t, "module")
	p.apply("9 added, 0 changed, 0 destroyed")
	if host := p.must("output", "-raw", "db_host"); !strings.HasPrefix(host, "rc1a-") {
		t.Errorf("неожиданный адрес базы %q", host)
	}
	p.destroy("9 destroyed")
}

func TestClusterChanges(t *testing.T) {
	const added = "0 added, 1 changed, 0 destroyed"
	p := newProject(t, "lesson")
	p.apply("5 added")
	p.edit("max_connections = 100", "max_connections = 200\n      work_mem = 8388608")
	p.apply(added)
	p.edit("disk_size          = 15", "disk_size          = 20", "s2.micro", "s2.small")
	p.apply(added)
	p.edit(`version = "17"`, `version = "18"`)
	p.apply(added)
	p.edit(`version = "17"`, `version = "18"`, `day  = "SAT"`, `day  = "SUN"`,
		`environment = "PRESTABLE"`, "environment = \"PRESTABLE\"\n  description = \"База\"\n  labels = { env = \"dev\" }")
	p.apply(added)
}

// У каждой версии свой набор настроек и свои значения по умолчанию.
func TestVersions(t *testing.T) {
	for _, version := range []string{"14", "15", "16", "16-1c", "18"} {
		t.Run(version, func(t *testing.T) {
			p := newProject(t, "lesson")
			p.edit(`version = "17"`, fmt.Sprintf("version = %q", version))
			p.apply("5 added")
		})
	}
}

func TestHostChanges(t *testing.T) {
	const second = "\n  host {\n    zone      = \"ru-central1-a\"\n    subnet_id = yandex_vpc_subnet.subnet.id\n  }\n}\n\nresource \"yandex_mdb_postgresql_user\""
	p := newProject(t, "lesson")
	p.apply("5 added")
	p.edit("}\n\nresource \"yandex_mdb_postgresql_user\"", second)
	p.apply("0 added, 1 changed")
	p.edit("subnet_id = yandex_vpc_subnet.subnet.id", "subnet_id = yandex_vpc_subnet.subnet.id\n    assign_public_ip = true")
	p.apply("0 added, 1 changed")
}

func TestUserAndDatabaseChanges(t *testing.T) {
	const guest = "\nresource \"yandex_mdb_postgresql_user\" \"guest\" {\n  cluster_id = yandex_mdb_postgresql_cluster.dbcluster.id\n  name       = \"guest\"\n  password   = \"guest-password\"\n  permission {\n    database_name = yandex_mdb_postgresql_database.db.name\n  }\n}\n"
	p := newProject(t, "lesson")
	p.apply("5 added")
	p.edit(`"hexlet-password"`, "\"another-password\"\n  conn_limit = 20")
	p.apply("0 added, 1 changed")
	p.edit("  lc_type    = \"en_US.UTF-8\"\n}\n", "  lc_type    = \"en_US.UTF-8\"\n  extension {\n    name = \"xml2\"\n  }\n}\n"+guest)
	p.apply("1 added, 2 changed")
	p.destroy("6 destroyed")
}

func TestDataSource(t *testing.T) {
	p := newProject(t, "lesson")
	p.apply("5 added")
	source := "\ndata \"yandex_mdb_postgresql_cluster\" \"found\" {\n  name = \"%s\"\n}\n\noutput \"host\" {\n  value = data.yandex_mdb_postgresql_cluster.found.host[0].fqdn\n}\n"
	p.write("data.tf", fmt.Sprintf(source, "tfhexlet"))
	p.apply("0 added, 0 changed")
	if host := p.must("output", "-raw", "host"); !strings.HasPrefix(host, "rc1a-") {
		t.Errorf("неожиданный адрес базы %q", host)
	}
	p.write("data.tf", fmt.Sprintf(source, "missing"))
	p.refuse("not found")
}

func TestMistakes(t *testing.T) {
	for name, test := range map[string]struct {
		was, now, message string
	}{
		"зона":         {"zone      = \"ru-central1-a\"", "zone      = \"ru-central1-b\"", "Хост просит зону ru-central1-b"},
		"пароль":       {"hexlet-password", "short", "от 8 до 128 символов"},
		"владелец":     {"yandex_mdb_postgresql_user.dbuser.name", `"nobody"`, "нет пользователя nobody"},
		"сеть строкой": {"network_id  = yandex_vpc_network.net.id", `network_id  = "tfhexlet"`, `нет ресурса (сеть) с id "tfhexlet"`},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProject(t, "lesson")
			p.edit(test.was, test.now)
			p.refuse(test.message)
			p.edit()
			p.apply("Apply complete!")
		})
	}
}
