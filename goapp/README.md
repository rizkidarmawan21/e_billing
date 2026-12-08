# eBilling ISP di Laravel Go

Aplikasi Go ada di direktori `goapp`. Aplikasi PHP di root repo jadi acuan untuk membandingkan perilaku dan menguji port.

## Jalankan demo lokal

Butuh Go 1.27.1. Dari direktori `goapp`, siapkan SQLite dan buat dua akun demo serta dua paket dengan pelanggan dummy.

```sh
go run . billing:setup
read -rs 'BILLING_DEMO_PASSWORD?Password demo (minimal 12 karakter): '
export BILLING_DEMO_PASSWORD
go run . billing:seed-demo
unset BILLING_DEMO_PASSWORD
SERVER_HOST=127.0.0.1 SERVER_PORT=8080 go run . serve
```

Sintaks `read` di atas untuk zsh. Buka [http://127.0.0.1:8080](http://127.0.0.1:8080). Masuk sebagai `owner@example.test` atau `admin@example.test` dengan password yang baru dimasukkan. Gunakan tombol **Generate Tagihan Bulanan** untuk membuat tagihan pelanggan demo.

## Build dan deploy

```sh
go test -race ./...
go vet ./...
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ebilling .
```

Binary sudah berisi template, CSS, ikon, dan logo. Build untuk OS dan arsitektur server. Salin binary ke folder aplikasi atau gunakan `Dockerfile` di direktori ini. Atur `SERVER_HOST`, `SERVER_PORT`, dan `APP_URL` sesuai lingkungan. Pakai direktori kerja atau volume yang writable jika memakai SQLite. Jalankan `ebilling billing:setup` sebelum start. `GET /up` memeriksa konektivitas DB.

`DATABASE_URL` menerima `sqlite:ebilling.sqlite` atau URL MySQL/MariaDB. Untuk menguji migrasi, arahkan ke salinan DB lama. `billing:setup` membuat tabel yang belum ada dan tabel pendukung Go. Hash password bcrypt PHP dan personal access token Sanctum yang tersimpan di DB didukung. Sesi browser dibuat ulang saat login ke Go. Atur `SESSION_SECURE_COOKIE=true` saat pakai HTTPS. Untuk link verifikasi gunakan `APP_KEY` dan URL publik app. Reset password dan kirim ulang verifikasi memakai konfigurasi SMTP dari `.env.example`.

Jalankan scheduler setiap menit dengan `ebilling schedule:run`. Jadwal tagihan jatuh pukul 00.05 WIB pada tanggal 1. Periode billing ikut waktu Jakarta, timestamp DB disimpan dalam UTC.

Prism sync default nonaktif. Untuk lingkungan yang sudah dikonfigurasi, set `SYNC_ENABLED` dan ketiga variabel `SYNC_PRISM_*` lewat environment. Jalankan `ebilling sync:work` sebagai proses pendamping. `ebilling sync:baseline` mengirim isi DB ke Prism dan `ebilling sync:reconcile` membandingkan jumlah paket, pelanggan, dan tagihan. Worker mencoba event sampai tiga kali. Setelah penyebab kegagalan diperbaiki, `ebilling sync:retry-failed` mengaktifkan lagi pengiriman event yang tertahan. Endpoint `/api/migration/stats` mempertahankan struktur statistik untuk rekonsiliasi dari sisi Prism.
