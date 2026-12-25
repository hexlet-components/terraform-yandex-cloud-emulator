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
| PostgreSQL | `yandex_mdb_postgresql_cluster` (ресурс и источник данных), `yandex_mdb_postgresql_user`, `yandex_mdb_postgresql_database` |

На остальные вызовы эмулятор отвечает ошибкой с именем метода. Проверена версия провайдера 0.272.0, с другими он может не сойтись. База данных при этом не запускается, у кластера есть только описание.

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

## Проверки

`mise run check` гоняет тот же набор, что CI: код на Go, уязвимости, разметку, опечатки, ссылки и workflows.
