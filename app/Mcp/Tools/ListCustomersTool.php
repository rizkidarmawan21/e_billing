<?php

namespace App\Mcp\Tools;

use App\Models\Customer;
use Illuminate\Json\Schema\JsonSchema;
use Laravel\Mcp\Request;
use Laravel\Mcp\Response;
use Laravel\Mcp\Server\Tool;

class ListCustomersTool extends Tool
{
    protected string $description = 'List customers using safe, non-contact fields with pagination and name/code search.';

    public function schema(JsonSchema $schema): array
    {
        return [
            'search' => $schema->string()->description('Optional customer name or customer-code search.'),
            'page' => $schema->integer()->description('Page number, starting at 1.'),
            'per_page' => $schema->integer()->description('Rows per page (1-100).'),
        ];
    }

    public function handle(Request $request): Response
    {
        $input = $request->validate([
            'search' => ['nullable', 'string', 'max:100'],
            'page' => ['nullable', 'integer', 'min:1'],
            'per_page' => ['nullable', 'integer', 'min:1', 'max:100'],
        ]);
        $customers = Customer::on('mcp_readonly')->select(['id', 'kode_pelanggan', 'nama', 'package_id'])
            ->with('package:id,nama_paket')
            ->when(filled($input['search'] ?? null), fn ($q) => $q->where(fn ($q) => $q
                ->where('nama', 'like', '%'.$input['search'].'%')
                ->orWhere('kode_pelanggan', 'like', '%'.$input['search'].'%')))
            ->orderBy('id')->paginate($input['per_page'] ?? 25, ['*'], 'page', $input['page'] ?? 1);

        return Response::json([
            'data' => $customers->getCollection()->map(fn ($customer) => [
                'id' => $customer->id,
                'customer_code' => $customer->kode_pelanggan,
                'name' => $customer->nama,
                'package' => $customer->package?->nama_paket,
            ]),
            'page' => $customers->currentPage(),
            'per_page' => $customers->perPage(),
            'total' => $customers->total(),
            'last_page' => $customers->lastPage(),
        ]);
    }
}
