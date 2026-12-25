data "yandex_compute_image" "ubuntu" {
  family = "ubuntu-2204-lts"
}

resource "yandex_vpc_network" "net" {
  name = "stand"
}

resource "yandex_vpc_subnet" "public" {
  name           = "public"
  network_id     = yandex_vpc_network.net.id
  v4_cidr_blocks = ["10.5.1.0/24"]
}

resource "yandex_vpc_subnet" "private" {
  name           = "private"
  network_id     = yandex_vpc_network.net.id
  v4_cidr_blocks = ["10.5.2.0/24"]
}

resource "yandex_compute_instance" "web" {
  name                      = "web"
  allow_stopping_for_update = true

  resources {
    cores  = 2
    memory = 2
  }

  boot_disk {
    initialize_params {
      image_id = data.yandex_compute_image.ubuntu.id
    }
  }

  network_interface {
    subnet_id = yandex_vpc_subnet.public.id
    nat       = true
  }
}

resource "yandex_compute_disk" "data" {
  name     = "data"
  type     = "network-ssd"
  size     = 10
  image_id = data.yandex_compute_image.ubuntu.id
  labels   = { env = "test" }
}

resource "yandex_compute_instance" "worker" {
  name     = "worker"
  hostname = "worker"

  resources {
    cores         = 2
    memory        = 1
    core_fraction = 20
  }

  boot_disk {
    disk_id = yandex_compute_disk.data.id
  }

  network_interface {
    subnet_id = yandex_vpc_subnet.private.id
  }

  scheduling_policy {
    preemptible = true
  }

  metadata = { ssh-keys = "ubuntu:key" }
}
