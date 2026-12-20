<?php

namespace App\Http\Controllers;

use App\Models\Payment;
use Illuminate\Http\Request;
use Symfony\Component\HttpFoundation\StreamedResponse;

class PaymentExportController extends Controller
{
    public function __invoke(Request $request): StreamedResponse
    {
        $filters = $request->validate([
            'search' => ['nullable', 'string', 'max:255'],
            'status' => ['nullable', 'in:belum_bayar,lunas'],
            'tahun' => ['nullable', 'integer', 'min:2020', 'max:2100'],
            'periode' => ['nullable', 'string', 'in:Januari,Februari,Maret,April,Mei,Juni,Juli,Agustus,September,Oktober,November,Desember'],
        ]);

        $query = Payment::query()->with('customer')
            ->when(filled($filters['search'] ?? null), fn ($q) => $q->whereHas('customer', fn ($c) => $c->where('nama', 'like', '%'.$filters['search'].'%')))
            ->when(filled($filters['status'] ?? null), fn ($q) => $q->where('status', $filters['status']))
            ->when(filled($filters['tahun'] ?? null), fn ($q) => $q->where('tahun', $filters['tahun']))
            ->when(filled($filters['periode'] ?? null), fn ($q) => $q->where('periode', $filters['periode']))
            ->orderBy('id');

        return response()->streamDownload(function () use ($query): void {
            $out = fopen('php://output', 'w');
            fwrite($out, "\xEF\xBB\xBF");
            fputcsv($out, ['Payment ID', 'Billing ID', 'Customer Name', 'Customer Code', 'Period', 'Year', 'Payment Date', 'Amount', 'Status']);
            $query->chunk(500, function ($payments) use ($out): void {
                foreach ($payments as $payment) {
                    $safe = static fn ($value) => is_string($value) && preg_match('/^[=+@\\-\\t\\r]/', $value) ? "'".$value : $value;
                    fputcsv($out, [$payment->id, $payment->id, $safe($payment->customer?->nama), $safe($payment->customer?->kode_pelanggan), $payment->periode, $payment->tahun, $payment->tanggal_bayar?->format('Y-m-d'), $payment->jumlah_tagihan, $payment->status]);
                }
            });
            fclose($out);
        }, 'payments-'.now()->toDateString().'.csv', ['Content-Type' => 'text/csv; charset=UTF-8']);
    }
}
