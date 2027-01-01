<?php

namespace App\Mcp\Tools;

use App\Models\Payment;
use Illuminate\Json\Schema\JsonSchema;
use Laravel\Mcp\Request;
use Laravel\Mcp\Response;
use Laravel\Mcp\Server\Tool;

class GetPaymentDetailsTool extends Tool
{
    protected string $description = 'Get one payment record by ID, including safe customer and package fields.';

    public function schema(JsonSchema $schema): array
    {
        return ['payment_id' => $schema->integer()->description('Payment ID.')->required()];
    }

    public function handle(Request $request): Response
    {
        $input = $request->validate(['payment_id' => ['required', 'integer', 'min:1']]);
        $p = Payment::on('mcp_readonly')->with(['customer:id,kode_pelanggan,nama', 'package:id,nama_paket'])->find($input['payment_id']);
        if (!$p) return Response::text('Payment not found.');

        return Response::json([
            'id' => $p->id, 'customer_id' => $p->customer_id,
            'customer_code' => $p->customer?->kode_pelanggan, 'customer_name' => $p->customer?->nama,
            'package' => $p->package?->nama_paket, 'period' => $p->periode, 'year' => $p->tahun,
            'amount' => $p->jumlah_tagihan, 'status' => $p->status, 'paid_at' => $p->tanggal_bayar?->toDateString(),
        ]);
    }
}
