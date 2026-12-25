data "yandex_compute_image" "img" {
  family = "ubuntu-2204-lts"
}

resource "yandex_vpc_network" "net" {
  name = "tfhexlet"
}

resource "yandex_vpc_subnet" "subnet" {
  name           = "tfhexlet"
  zone           = "ru-central1-a"
  network_id     = yandex_vpc_network.net.id
  v4_cidr_blocks = ["10.5.0.0/24"]
}

resource "yandex_compute_instance" "web" {
  name = "web-1"

  resources {
    cores  = 2
    memory = 2
  }

  boot_disk {
    initialize_params {
      image_id = data.yandex_compute_image.img.id
    }
  }

  network_interface {
    subnet_id = yandex_vpc_subnet.subnet.id
    nat       = true
  }
}

resource "yandex_dns_zone" "zone" {
  name   = "example"
  zone   = "example.com."
  public = true
}

resource "yandex_dns_recordset" "web" {
  zone_id = yandex_dns_zone.zone.id
  name    = "web.example.com."
  type    = "A"
  ttl     = 200
  data    = [yandex_compute_instance.web.network_interface[0].nat_ip_address]
}

resource "yandex_iam_service_account" "sa" {
  name = "storage"
}

resource "yandex_resourcemanager_folder_iam_member" "editor" {
  folder_id = "training-folder"
  role      = "storage.editor"
  member    = "serviceAccount:${yandex_iam_service_account.sa.id}"
}
