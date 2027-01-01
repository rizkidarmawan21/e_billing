<?php

namespace Tests\Feature;

use App\Models\User;
use Illuminate\Foundation\Testing\RefreshDatabase;
use Illuminate\Support\Facades\DB;
use Tests\TestCase;

class PaymentYearFilterTest extends TestCase
{
    use RefreshDatabase;

    private int $package;

    private int $customer;

    protected function setUp(): void
    {
        parent::setUp();
        $this->travelTo(\Carbon\Carbon::parse('2027-01-01 09:00:00'));
        $this->package = DB::table('packages')->insertGetId(['nama_paket' => 'Standard', 'kecepatan' => '10 Mbps', 'harga' => 125000]);
        $this->customer = DB::table('customers')->insertGetId(['kode_pelanggan' => 'C-1', 'nama' => 'Andi', 'no_hp' => '1', 'alamat' => 'x', 'package_id' => $this->package]);
        $this->actingAs(User::factory()->create(['role' => 'owner']));
    }

    public function test_all_payments_lists_every_bill_of_the_selected_year(): void
    {
        $november = $this->bill('November', 2026, '2026-11-05');
        $december = $this->bill('Desember', 2026, '2026-12-05');
        $this->bill('Desember', 2025, '2025-12-05');

        $ids = fn ($rows) => $rows->map(fn ($row) => $row->currentPayment?->id)->all();
        $this->get('/payments')->assertOk()->assertViewHas('customers', fn ($rows) => $ids($rows) === [null])
            ->assertSee('<option value="2026"', false)->assertSee('<option value="2027"', false);
        $this->get('/payments?tahun=2026')->assertOk()
            ->assertViewHas('customers', fn ($rows) => $ids($rows) === [$december, $november])
            ->assertSee('payments/export?tahun=2026', false);
        $this->get('/payments?tahun=2026&periode=November')
            ->assertViewHas('customers', fn ($rows) => $ids($rows) === [$november]);
        $this->get('/payments?tahun=2026&search=Tidak+Ada')->assertOk()->assertSee('Tidak ada tagihan');
        $this->get('/payments?tahun=&periode=&search=')->assertOk()->assertSee('Andi');
        $this->get('/payments?tahun=abc')->assertSessionHasErrors('tahun');
    }

    public function test_year_survives_pagination_and_editing_a_bill(): void
    {
        foreach (array_slice(\App\Models\Payment::MONTHS, 0, 11) as $month) {
            $id = $this->bill($month, 2026);
        }
        $this->get('/payments?tahun=2026')->assertOk()->assertSee('tahun=2026&amp;page=2', false);
        $this->get('/payments?tahun=2026&page=2')->assertOk()->assertViewHas('customers', fn ($rows) => $rows->count() === 1);
        $this->put('/payments/'.$id.'?tahun=2026&page=2', [
            'customer_id' => $this->customer, 'package_id' => $this->package, 'periode' => 'Desember',
            'tahun' => 2025, 'jumlah_tagihan' => 125000, 'status' => 'belum_bayar',
        ])->assertRedirect('/payments?tahun=2026&page=2');
        $this->assertDatabaseHas('payments', ['id' => $id, 'periode' => 'Desember', 'tahun' => 2025]);
    }

    public function test_paid_list_filters_by_billing_period(): void
    {
        $old = $this->bill('Desember', 2025, '2026-01-03');
        $new = $this->bill('Desember', 2026, '2026-12-05');
        $this->get('/payments/paid')->assertViewHas('payments', fn ($rows) => $rows->pluck('id')->all() === [$new, $old]);
        $this->get('/payments/paid?tahun=2025&periode=Desember')->assertOk()
            ->assertViewHas('payments', fn ($rows) => $rows->pluck('id')->all() === [$old]);
    }

    public function test_owner_dashboard_shows_a_previous_year(): void
    {
        $this->bill('November', 2026, '2026-11-05');
        $this->bill('Desember', 2026);
        $this->bill('Januari', 2027);

        $this->get('/owner/dashboard')->assertOk()->assertSee('Januari 2027')->assertViewHas('totalTagihan', 125000);
        $year = $this->get('/owner/dashboard?tahun=2026')->assertOk()->viewData();
        $this->assertSame(250000.0, (float) $year['totalTagihan']);
        $this->assertSame(125000.0, (float) $year['pendapatan']);
        $this->assertSame(125000.0, (float) $year['pendapatanPerBulan'][10]);
        $this->assertSame(1, $year['tunggakanPerBulan'][11]);
        $month = $this->get('/owner/dashboard?tahun=2026&filter_active=1&months[]=Desember')->assertOk()->viewData();
        $this->assertSame(125000.0, (float) $month['totalTagihan']);
        $this->assertSame(0.0, (float) $month['pendapatan']);
    }

    public function test_fallback_keeps_revenue_and_missing_bills_on_the_right_month(): void
    {
        $this->bill('Desember', 2026, '2026-12-05');
        $view = $this->get('/owner/dashboard')->assertOk()
            ->assertSee('Desember 2026')->assertSee('Periode berjalan: Januari 2027')->viewData();
        $this->assertSame(125000.0, (float) $view['pendapatan']);
        $this->assertSame(1, $view['customersWithoutBills']->total());
    }

    public function test_admin_dashboard_offers_the_current_year_before_it_has_bills(): void
    {
        $this->bill('Desember', 2026);
        $this->actingAs(User::factory()->create(['role' => 'admin']));
        $this->get('/dashboard')->assertOk()->assertViewHas('tahunList', fn ($years) => $years->all() === [2027, 2026]);
    }

    public function test_scheduled_generation_bills_the_new_month_in_jakarta_time(): void
    {
        // 00:05 WIB tanggal 1 = 17:05 UTC tanggal 31 bulan sebelumnya.
        $this->travelTo(\Carbon\Carbon::parse('2026-12-31 17:05:00', 'UTC'));
        $event = collect(app(\Illuminate\Console\Scheduling\Schedule::class)->events())
            ->first(fn ($event) => str_contains($event->command, 'app:generate-monthly-payments'));
        $this->assertTrue($event->isDue(app()));

        $this->artisan('app:generate-monthly-payments')->assertSuccessful();
        $this->assertDatabaseCount('payments', 1);
        $this->assertDatabaseHas('payments', ['periode' => 'Januari', 'tahun' => 2027]);
    }

    private function bill(string $month, int $year, ?string $paidAt = null): int
    {
        return DB::table('payments')->insertGetId([
            'customer_id' => $this->customer, 'package_id' => $this->package, 'periode' => $month, 'tahun' => $year,
            'jumlah_tagihan' => 125000, 'status' => $paidAt ? 'lunas' : 'belum_bayar', 'tanggal_bayar' => $paidAt,
        ]);
    }
}
