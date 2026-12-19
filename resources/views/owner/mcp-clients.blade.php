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
            <div class="col-auto"><button class="btn btn-primary" type="submit">Buat client</button></div>
        </form>
    </div>
</div>

<div class="card border-0 shadow-sm">
    <div class="card-body p-3 p-md-4">
        <div class="table-responsive" tabindex="0" role="region" aria-label="Daftar client MCP">
            <table class="table align-middle">
                <thead><tr><th>Client</th><th>Status</th><th>Dibuat</th><th>Aksi</th></tr></thead>
                <tbody>
                @forelse ($clients as $client)
                    <tr>
                        <td class="fw-semibold">{{ $client->name }}</td>
                        <td><span class="badge {{ $client->active ? 'bg-success' : 'bg-secondary' }}">{{ $client->active ? 'Aktif' : 'Dicabut' }}</span></td>
                        <td>{{ $client->created_at }}</td>
                        <td>
                            <div class="d-flex flex-wrap gap-2">
                                <form action="{{ route('owner.mcp-clients.rotate', $client->id) }}" method="POST">@csrf<button class="btn btn-sm btn-outline-primary" type="submit">Rotasi token</button></form>
                                @if ($client->active)
                                    <form action="{{ route('owner.mcp-clients.revoke', $client->id) }}" method="POST" onsubmit="return confirm('Cabut akses client ini?')">@csrf @method('DELETE')<button class="btn btn-sm btn-outline-danger" type="submit">Cabut akses</button></form>
                                @endif
                            </div>
                        </td>
                    </tr>
                @empty
                    <tr><td colspan="4" class="text-center text-muted py-4">Belum ada client terdaftar.</td></tr>
                @endforelse
                </tbody>
            </table>
        </div>
    </div>
</div>
@endsection
