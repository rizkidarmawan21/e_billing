<?php

namespace App\Mcp\Tools;

use App\Models\Payment;
use Illuminate\Json\Schema\JsonSchema;
use Laravel\Mcp\Request;
use Laravel\Mcp\Response;
use Laravel\Mcp\Server\Tool;

class ListPaymentsTool extends Tool
{
    protected string $description = 'List billing payments with validated period, status and customer search filters.';

    public function schema(JsonSchema $schema): array
    {
        return [
            'customer_id' => $schema->integer()->description('Optional customer ID.'),
            'year' => $schema->integer()->description('Optional billing year.'),
            'period' => $schema->string()->description('Optional Indonesian billing month.'),
            'status' => $schema->string()->description('Optional status: lunas or belum_bayar.'),
            'page' => $schema->integer()->description('Page number.'),
            'per_page' => $schema->integer()->description('Rows per page (1-100).'),
        ];
    }

    public function handle(Request $request): Response
    {
        $input = $request->validate([
            'customer_id' => ['nullable', 'integer', 'min:1'],
            'year' => ['nullable', 'integer', 'min:2020', 'max:2100'],
            'period' => ['nullable', 'in:Januari,Februari,Maret,April,Mei,Juni,Juli,Agustus,September,Oktober,November,Desember'],
            'status' => ['nullable', 'in:lunas,belum_bayar'],
            'page' => ['nullable', 'integer', 'min:1'],
            'per_page' => ['nullable', 'integer', 'min:1', 'max:100'],
        ]);
        $payments = Payment::on('mcp_readonly')->with(['customer:id,kode_pelanggan,nama', 'package:id,nama_paket'])
            ->when(isset($input['customer_id']), fn ($q) => $q->where('customer_id', $input['customer_id']))
            ->when(isset($input['year']), fn ($q) => $q->where('tahun', $input['year']))
            ->when(isset($input['period']), fn ($q) => $q->where('periode', $input['period']))
            ->when(isset($input['status']), fn ($q) => $q->where('status', $input['status']))
            ->orderByDesc('tahun')->orderByDesc('id')
            ->paginate($input['per_page'] ?? 25, ['*'], 'page', $input['page'] ?? 1);

        return Response::json([
            'data' => $payments->getCollection()->map(fn ($p) => [
                'id' => $p->id, 'customer_id' => $p->customer_id,
                'customer_code' => $p->customer?->kode_pelanggan, 'customer_name' => $p->customer?->nama,
                'package' => $p->package?->nama_paket, 'period' => $p->periode, 'year' => $p->tahun,
                'amount' => $p->jumlah_tagihan, 'status' => $p->status, 'paid_at' => $p->tanggal_bayar?->toDateString(),
            ]),
            'page' => $payments->currentPage(), 'per_page' => $payments->perPage(),
            'total' => $payments->total(), 'last_page' => $payments->lastPage(),
        ]);
    }
}
