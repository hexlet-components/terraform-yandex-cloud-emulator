terraform {
  required_providers {
    yandex = {
      source  = "yandex-cloud/yandex"
      version = "0.272.0"
    }
  }
}

variable "endpoint" {
  type = string
}

provider "yandex" {
  endpoint  = var.endpoint
  token     = "t1.training.token"
  folder_id = "training-folder"
  zone      = "ru-central1-a"
}
