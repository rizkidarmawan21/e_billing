<?php

namespace Tests\Feature;

use App\Models\User;
use Illuminate\Foundation\Testing\RefreshDatabase;
use Illuminate\Support\Facades\DB;
use Tests\TestCase;

class PaymentExportTest extends TestCase
{
    use RefreshDatabase;

    public function test_export_streams_all_matching_payments_with_csv_safe_values(): void
    {
        $package = DB::table('packages')->insertGetId(['nama_paket' => 'Fiber', 'kecepatan' => '100 Mbps', 'harga' => 100]);
        $customer = DB::table('customers')->insertGetId(['kode_pelanggan' => 'C-1', 'nama' => '=SUM(A1:A2)', 'no_hp' => '123', 'alamat' => 'Somewhere', 'package_id' => $package]);
        DB::table('payments')->insert([
            ['customer_id' => $customer, 'package_id' => $package, 'periode' => 'Januari', 'tahun' => 2025, 'jumlah_tagihan' => 100, 'status' => 'lunas', 'tanggal_bayar' => '2025-01-10'],
            ['customer_id' => $customer, 'package_id' => $package, 'periode' => 'Februari', 'tahun' => 2025, 'jumlah_tagihan' => 200, 'status' => 'belum_bayar', 'tanggal_bayar' => null],
        ]);

        $response = $this->actingAs(User::factory()->create(['role' => 'admin']))
            ->get('/payments/export?status=lunas')
            ->assertOk()
            ->assertHeader('content-type', 'text/csv; charset=UTF-8')
            ->assertHeader('content-disposition', 'attachment; filename=payments-'.now()->toDateString().'.csv');
        $csv = $response->streamedContent();
        $this->assertStringContainsString("'=SUM(A1:A2)", $csv);
        $this->assertStringContainsString('Januari,2025,2025-01-10,100.00,lunas', $csv);
        $this->assertStringNotContainsString('Februari', $csv);
    }

    public function test_only_admin_and_owner_can_export(): void
    {
        $this->get('/payments/export')->assertRedirect('/login');
        $this->actingAs(User::factory()->create(['role' => 'guest']))
            ->get('/payments/export')->assertForbidden();
    }

    public function test_export_rejects_invalid_filters(): void
    {
        $this->actingAs(User::factory()->create(['role' => 'owner']))
            ->get('/payments/export?status=unknown')
            ->assertSessionHasErrors('status');
    }
}
