@extends('owner.layout')

@section('header', 'Akses MCP')

@section('content')
<div class="card border-0 shadow-sm mb-4">
    <div class="card-body p-3 p-md-4">
        <h5 class="fw-semibold">Client MCP read-only</h5>
        <p class="text-muted">Buat client khusus. Token hanya ditampilkan saat dibuat atau dirotasi.</p>

        @if (session('issued_token'))
            <div class="alert alert-warning" role="alert">
                <strong>Simpan token ini sekarang.</strong> Token tidak akan ditampilkan lagi.
                <input class="form-control mt-2 font-monospace" readonly type="password" value="{{ session('issued_token') }}" id="issued-token">
                <button class="btn btn-sm btn-outline-secondary mt-2" type="button" onclick="const i=document.getElementById('issued-token'); i.type=i.type==='password'?'text':'password'">Tampilkan / sembunyikan</button>
            </div>
        @endif
        @if (session('success')) <div class="alert alert-success">{{ session('success') }}</div> @endif
        @if ($errors->any()) <div class="alert alert-danger">{{ $errors->first() }}</div> @endif

        <form action="{{ route('owner.mcp-clients.store') }}" method="POST" class="row g-2 align-items-end">
            @csrf
            <div class="col-12 col-md-6">
                <label for="client-name" class="form-label">Nama client</label>
                <input id="client-name" name="name" class="form-control" maxlength="80" pattern="[A-Za-z0-9._-]+" required value="{{ old('name') }}" autocomplete="off">
            </div>
            <div class="col-12 col-md-4">
                <label for="client-ips" class="form-label">IP allowlist (opsional, satu per baris)</label>
                <textarea id="client-ips" name="allowed_ips" class="form-control font-monospace" rows="2" placeholder="192.0.2.10&#10;2001:db8::/32">{{ old('allowed_ips') }}</textarea>
                <small class="text-muted">Kosong = izinkan semua IP; bisa isi alamat atau CIDR.</small>
            </div>
            <div class="col-6 col-md-2">
                <label for="client-expiry" class="form-label">Masa berlaku</label>
                <input id="client-expiry" name="expires_in_days" type="number" class="form-control" min="1" max="90" value="{{ old('expires_in_days', 90) }}" required>
            </div>
            <div class="col-auto"><button class="btn btn-primary" type="submit">Buat client & token</button></div>
        </form>
    </div>
</div>

<div class="card border-0 shadow-sm">
    <div class="card-body p-3 p-md-4">
        <div class="table-responsive" tabindex="0" role="region" aria-label="Daftar client MCP">
            <table class="table align-middle">
                <thead><tr><th>Client</th><th>Status</th><th>Allowlist IP</th><th>Token berlaku sampai</th><th>Aksi</th></tr></thead>
                <tbody>
                @forelse ($clients as $client)
                    @php($expired = now()->greaterThanOrEqualTo($client->expires_at))
                    <tr>
                        <td class="fw-semibold">{{ $client->name }}<small class="d-block text-muted">Dibuat {{ $client->created_at }}</small></td>
                        <td><span class="badge {{ !$client->active ? 'bg-secondary' : ($expired ? 'bg-danger' : 'bg-success') }}">{{ !$client->active ? 'Dicabut' : ($expired ? 'Expired' : 'Aktif') }}</span></td>
                        <td>
                            <form action="{{ route('owner.mcp-clients.update', $client->id) }}" method="POST" class="d-flex flex-column gap-2">
                                @csrf @method('PATCH')
                                <textarea class="form-control form-control-sm font-monospace" name="allowed_ips" rows="2" aria-label="Allowlist IP untuk {{ $client->name }}" placeholder="Kosong = semua IP">{{ str_replace(',', "\n", $client->allowed_ips ?? '') }}</textarea>
                                <button class="btn btn-sm btn-outline-secondary align-self-start" type="submit">Simpan IP</button>
                            </form>
                        </td>
                        <td>{{ $client->expires_at }}</td>
                        <td>
                            <div class="d-flex flex-column gap-2">
                                <form action="{{ route('owner.mcp-clients.rotate', $client->id) }}" method="POST" class="d-flex gap-1">
                                    @csrf
                                    <input class="form-control form-control-sm" style="max-width:5rem" type="number" name="expires_in_days" aria-label="Masa berlaku token baru (hari)" min="1" max="90" value="90" required>
                                    <button class="btn btn-sm btn-outline-primary" type="submit">Rotasi</button>
                                </form>
                                <form action="{{ route('owner.mcp-clients.destroy', $client->id) }}" method="POST" onsubmit="return confirm('Hapus token dan client ini permanen? Akses langsung dicabut.')">
                                    @csrf @method('DELETE')<button class="btn btn-sm btn-outline-danger" type="submit">Hapus token</button>
                                </form>
                            </div>
                        </td>
                    </tr>
                @empty
                    <tr><td colspan="5" class="text-center text-muted py-4">Belum ada client terdaftar.</td></tr>
                @endforelse
                </tbody>
            </table>
        </div>
    </div>
</div>
@endsection
