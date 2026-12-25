<div align="center">

<a href="https://hexlet.io/?utm_source=github&utm_medium=link&utm_campaign=terraform-yandex-cloud-emulator">
    <picture>
        <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/Hexlet/brand-assets/master/images/svg/hexlet_wordmark_white_rus.svg">
        <img src="https://raw.githubusercontent.com/Hexlet/brand-assets/master/images/svg/hexlet_wordmark_primary_rus.svg" alt="Хекслет" height="64">
    </picture>
</a>

# Эмулятор Yandex Cloud для Terraform

[![CI](https://github.com/hexlet-components/terraform-yandex-cloud-emulator/actions/workflows/main.yml/badge.svg)](https://github.com/hexlet-components/terraform-yandex-cloud-emulator/actions/workflows/main.yml)
[![Check](https://github.com/hexlet-components/terraform-yandex-cloud-emulator/actions/workflows/check.yml/badge.svg)](https://github.com/hexlet-components/terraform-yandex-cloud-emulator/actions/workflows/check.yml)

</div>

Компонент создаёт и поддерживает команда [Хекслета](https://hexlet.io/?utm_source=github&utm_medium=link&utm_campaign=terraform-yandex-cloud-emulator), образовательного проекта.

Программа отвечает настоящему провайдеру `yandex-cloud/yandex` на локальном адресе и хранит ресурсы в памяти. Она сделана для практик к курсу [«Terraform: Основы»](https://ru.hexlet.io/courses/terraform-basics). Студент пишет те же ресурсы `yandex_*`, что в уроке, и запускает `plan`, `apply` и `destroy` без токена и расходов. Если эмулятор ответит провайдеру не так, как настоящее облако, у студента упадёт верное решение или `plan` будет каждый раз предлагать правку.

Это неофициальный учебный проект, с Yandex он не связан.

## Что поддерживается

| Раздел | Ресурсы |
| --- | --- |
| Сети | `yandex_vpc_network`, `yandex_vpc_subnet` |
| Серверы | `yandex_compute_instance`, `yandex_compute_disk`, источники данных `yandex_compute_instance` и `yandex_compute_image` (семейства `ubuntu-2204-lts` и `ubuntu-2404-lts`) |
| Балансировщик | `yandex_lb_network_load_balancer`, `yandex_lb_target_group` |
| DNS | `yandex_dns_zone` (ресурс и источник данных), `yandex_dns_recordset` |
| Доступ | `yandex_iam_service_account`, `yandex_resourcemanager_folder_iam_member` |
| PostgreSQL | `yandex_mdb_postgresql_cluster` (ресурс и источник данных), `yandex_mdb_postgresql_user`, `yandex_mdb_postgresql_database` |

На остальные вызовы эмулятор отвечает ошибкой с именем метода. Бакет `yandex_storage_bucket` сюда не входит, провайдер создаёт его через S3 по отдельному адресу. Проверена версия провайдера 0.272.0, с другими он может не сойтись. Серверы и базы данных при этом не запускаются, от них есть только описание. Балансировщик не передаёт трафик, записи DNS не отвечают на запросы, а роли хранятся, но ничего не запрещают.

## Запуск

```sh
mise run setup
mise run test
mise run build
```

`make <задача>` вызывает ту же задачу mise. Тесты запускают настоящий Terraform и после каждого `apply` требуют пустой `plan`. Провайдеров для них скачивает `mise run providers`, нужен Linux на x86_64 и около 200 МБ места.

Собранный `dist/terraform-yandex-cloud-emulator` слушает `127.0.0.1:5443` и читает `cert.pem` и `key.pem` из каталога `CLOUD_TLS_DIR`, по умолчанию `/opt/cloud/tls`. Провайдер работает только по TLS, поэтому сертификат добавляется в доверенные, а адрес указывается в настройках провайдера.

```terraform
provider "yandex" {
  endpoint  = "127.0.0.1:5443"
  token     = "t1.training.token"
  folder_id = "training-folder"
  zone      = "ru-central1-a"
}
```

## Страница

На порту из `WEB_PORT`, по умолчанию 8080, открывается страница с сетями, подсетями, серверами, базами и балансировщиками. Линия от блока «Интернет» ведёт к тем из них, у кого есть внешний адрес, а от балансировщика линии идут к серверам его целевых групп. Те же данные в JSON отдаёт `/api/cloud`.

## Проверки

`mise run check` гоняет тот же набор, что CI: код на Go, уязвимости, разметку, опечатки, ссылки и workflows.
