<?php

namespace App\Mcp\Tools;

use App\Models\Customer;
use Illuminate\Json\Schema\JsonSchema;
use Laravel\Mcp\Request;
use Laravel\Mcp\Response;
use Laravel\Mcp\Server\Tool;

class GetCustomerDetailsTool extends Tool
{
    protected string $description = 'Get a customer profile and recent billing history, excluding phone number and address.';

    public function schema(JsonSchema $schema): array
    {
        return ['customer_id' => $schema->integer()->description('Customer ID.')->required()];
    }

    public function handle(Request $request): Response
    {
        $input = $request->validate(['customer_id' => ['required', 'integer', 'min:1']]);
        $customer = Customer::on('mcp_readonly')->select(['id', 'kode_pelanggan', 'nama', 'package_id'])
            ->with('package:id,nama_paket')->find($input['customer_id']);
        if (!$customer) return Response::text('Customer not found.');

        return Response::json([
            'id' => $customer->id,
            'customer_code' => $customer->kode_pelanggan,
            'name' => $customer->nama,
            'package' => $customer->package?->nama_paket,
            'payments' => $customer->payments()->select(['id', 'customer_id', 'periode', 'tahun', 'jumlah_tagihan', 'status', 'tanggal_bayar'])
                ->latest('tahun')->latest('id')->limit(24)->get(),
        ]);
    }
}
