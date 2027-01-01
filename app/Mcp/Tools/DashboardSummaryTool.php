<?php

namespace App\Mcp\Tools;

use App\Models\Customer;
use App\Models\Payment;
use Illuminate\Json\Schema\JsonSchema;
use Laravel\Mcp\Request;
use Laravel\Mcp\Response;
use Laravel\Mcp\Server\Tool;

class DashboardSummaryTool extends Tool
{
    protected string $description = 'Return dashboard counts and amounts for a selected billing period.';

    public function schema(JsonSchema $schema): array
    {
        return [
            'year' => $schema->integer()->description('Year; defaults to current year.'),
            'period' => $schema->string()->description('Indonesian month; defaults to current month.'),
        ];
    }

    public function handle(Request $request): Response
    {
        $input = $request->validate([
            'year' => ['nullable', 'integer', 'min:2020', 'max:2100'],
            'period' => ['nullable', 'in:Januari,Februari,Maret,April,Mei,Juni,Juli,Agustus,September,Oktober,November,Desember'],
        ]);
        $months = [1 => 'Januari', 'Februari', 'Maret', 'April', 'Mei', 'Juni', 'Juli', 'Agustus', 'September', 'Oktober', 'November', 'Desember'];
        $year = $input['year'] ?? now()->year;
        $period = $input['period'] ?? $months[now()->month];
        $payments = Payment::on('mcp_readonly')->where('tahun', $year)->where('periode', $period);
        $paid = (clone $payments)->where('status', 'lunas');
        $unpaid = (clone $payments)->where('status', 'belum_bayar');

        return Response::json([
            'period' => $period, 'year' => $year,
            'customer_count' => (clone $payments)->distinct('customer_id')->count('customer_id'),
            'billed_amount' => (clone $payments)->sum('jumlah_tagihan'),
            'revenue_amount' => (clone $paid)->sum('jumlah_tagihan'),
            'paid_customers' => (clone $paid)->distinct('customer_id')->count('customer_id'),
            'unpaid_customers' => (clone $unpaid)->distinct('customer_id')->count('customer_id'),
            'unpaid_amount' => (clone $unpaid)->sum('jumlah_tagihan'),
        ]);
    }
}
