<?php

namespace App\Http\Controllers;

use App\Models\Payment;
use App\Models\Customer;
use App\Models\Package;
use Illuminate\Http\Request;
use Illuminate\Support\Arr;
use Illuminate\Validation\Rule;
use Illuminate\Support\Facades\Validator;

class PaymentController extends Controller
{
   /**
 * Menampilkan daftar tagihan bulan aktif.
 */
public function index(Request $request)
{
    $filters = $request->validate([
        'search' => ['nullable', 'string', 'max:255'],
        'tahun' => ['nullable', 'integer', 'min:2020', 'max:2100'],
        'periode' => ['nullable', 'string', Rule::in(Payment::MONTHS)],
    ]);
    $filters = array_filter($filters, 'filled');
    $search = $filters['search'] ?? null;
    $years = Payment::billingYears();

    // Tahun/bulan dipilih: tampilkan semua tagihan di periode itu,
    // satu baris per tagihan. Tanpa filter: satu baris per pelanggan.
    if (isset($filters['tahun']) || isset($filters['periode'])) {
        $customers = $this->billsForPeriod($filters);

        return view('payments.index', compact('customers', 'search', 'filters', 'years'));
    }

    $now = now();

    $namaBulan = [
        1 => 'Januari',
        2 => 'Februari',
        3 => 'Maret',
        4 => 'April',
        5 => 'Mei',
        6 => 'Juni',
        7 => 'Juli',
        8 => 'Agustus',
        9 => 'September',
        10 => 'Oktober',
        11 => 'November',
        12 => 'Desember',
    ];

    // Bulan dan tahun yang sedang aktif
    $bulanAktif = $now->month;
    $periode = $namaBulan[$bulanAktif];
    $tahun = $now->year;

    $customers = Customer::with([
        'package',
        'payments' => function ($query) {
            $query->with('package')
                ->orderBy('tahun')
                ->orderBy('id');
        }
    ])
    ->when($search, function ($query, $search) {
        $query->where('nama', 'like', '%' . $search . '%');
    })
    ->whereNotNull('package_id')
    ->latest()
    ->paginate(10)
    ->withQueryString();

    foreach ($customers as $customer) {

        // Ambil payment yang periodenya tidak melebihi bulan aktif
        $paymentsSampaiBulanAktif = $customer->payments
            ->filter(function ($payment) use ($bulanAktif, $tahun, $namaBulan) {


                $bulanPayment = array_search(
                    $payment->periode,
                    $namaBulan
                );

                  if ($bulanPayment === false) {
                    return false;
                }

                 // Tahun sebelumnya tetap termasuk
                if ($payment->tahun < $tahun) {
                    return true;
                }

                 // Tahun setelah tahun aktif tidak termasuk
                if ($payment->tahun > $tahun) {
                    return false;
                }

                  // Tahun sama: hanya sampai bulan aktif
                return $bulanPayment <= $bulanAktif;
            });

            // Cari tunggakan paling lama
        $tunggakan = $paymentsSampaiBulanAktif
            ->where('status', 'belum_bayar')
            ->sortBy(function ($payment) use ($namaBulan) {

                $bulanPayment = array_search(
                    $payment->periode,
                    $namaBulan
                );

                return ($payment->tahun * 100)
                    + ($bulanPayment ?: 0);
            })
            ->first();

        if ($tunggakan) {

            // Jika ada tunggakan, tampilkan tunggakan paling lama
            $customer->currentPayment = $tunggakan;

        } else {

            // Jika tidak ada tunggakan,
            // tampilkan payment bulan aktif
            $customer->currentPayment = $paymentsSampaiBulanAktif
                ->first(function ($payment) use ($periode, $tahun) {

                    return $payment->periode === $periode
                        && $payment->tahun == $tahun;
                });
        }
    }

    return view('payments.index', compact(
        'customers',
        'search',
        'filters',
        'years'
    ));
}

    private function billsForPeriod(array $filters)
    {
        $monthSql = 'CASE payments.periode '.collect(Payment::MONTHS)
            ->map(fn ($name, $number) => "WHEN '$name' THEN $number")->implode(' ').' ELSE 0 END';

        return Payment::query()
            ->join('customers', 'customers.id', '=', 'payments.customer_id')
            ->when(isset($filters['tahun']), fn ($q) => $q->where('payments.tahun', $filters['tahun']))
            ->when(isset($filters['periode']), fn ($q) => $q->where('payments.periode', $filters['periode']))
            ->when(isset($filters['search']), fn ($q) => $q->where('customers.nama', 'like', '%'.$filters['search'].'%'))
            ->select('payments.*')->with(['customer', 'package'])
            ->orderByDesc('payments.tahun')->orderByRaw($monthSql.' DESC')
            ->orderBy('customers.nama')->orderBy('payments.id')
            ->paginate(10)->appends($filters)
            ->through(function (Payment $payment) {
                // Clone: satu pelanggan bisa muncul di beberapa baris.
                $customer = clone $payment->customer;
                $customer->setRelation('package', $payment->package);
                $customer->currentPayment = $payment;

                return $customer;
            });
    }

    public function paid(Request $request)
    {
        $filters = $request->validate([
            'search' => ['nullable', 'string', 'max:255'],
            'tahun' => ['nullable', 'integer', 'min:2020', 'max:2100'],
            'periode' => ['nullable', 'string', Rule::in(Payment::MONTHS)],
        ]);
        $payments = Payment::query()->with('customer')
            ->where('status', 'lunas')
            ->when(filled($filters['search'] ?? null), fn ($query) => $query->whereHas(
                'customer', fn ($customer) => $customer->where('nama', 'like', '%'.$filters['search'].'%')
            ))
            ->when(filled($filters['tahun'] ?? null), fn ($query) => $query->where('tahun', $filters['tahun']))
            ->when(filled($filters['periode'] ?? null), fn ($query) => $query->where('periode', $filters['periode']))
            ->orderByDesc('tanggal_bayar')->orderByDesc('id')
            ->paginate(10)->appends($filters);

        $years = Payment::billingYears();

        return view('payments.paid', compact('payments', 'filters', 'years'));
    }

    /**
     * Form tambah tagihan.
     */
    public function create()
{
    $customers = Customer::with('package')
        ->orderBy('nama')
        ->get();

    $packages = Package::orderBy('harga')->get();

    return view('payments.create', compact('customers', 'packages'));
}

    /**
     * Menyimpan tagihan.
     */
    public function store(Request $request)
    {

if ($request->status === 'lunas') {
    $request->merge([
        'tanggal_bayar' => $request->tanggal_bayar ?? now()->toDateString(),
    ]);
} else {
    $request->merge([
        'tanggal_bayar' => null,
    ]);
}

      $validated = $request->validate([
    'customer_id' => [
        'required',
        'exists:customers,id',
        Rule::unique('payments')->where(function ($query) use ($request) {
            return $query
                ->where('periode', $request->periode)
                ->where('tahun', $request->tahun);
        }),
    ],
    'package_id' => ['required', 'exists:packages,id'],
    'periode' => ['required', 'string', 'max:20'],
    'tahun' => ['required', 'integer', 'min:2020', 'max:2100'],
    'jumlah_tagihan' => ['required', 'numeric', 'min:0'],
    'status' => ['required', 'in:belum_bayar,lunas'],
    'tanggal_bayar' => ['nullable', 'date', 'required_if:status,lunas'],
]);

        Payment::create($validated);

        return redirect()
            ->route('payments.index')
            ->with('success', 'Tagihan berhasil ditambahkan.');
    }

    public function generateMonthly()
{
    $now = now();

    $namaBulan = [
        1 => 'Januari',
        2 => 'Februari',
        3 => 'Maret',
        4 => 'April',
        5 => 'Mei',
        6 => 'Juni',
        7 => 'Juli',
        8 => 'Agustus',
        9 => 'September',
        10 => 'Oktober',
        11 => 'November',
        12 => 'Desember',
    ];

    $periode = $namaBulan[$now->month];
    $tahun = $now->year;

    $customers = Customer::with('package')
        ->orderBy('nama')
        ->get();

    $jumlahDibuat = 0;

    foreach ($customers as $customer) {

        // Customer yang belum memiliki paket dilewati
        if (!$customer->package) {
            continue;
        }

        $payment = Payment::firstOrCreate(
            [
                'customer_id' => $customer->id,
                'periode' => $periode,
                'tahun' => $tahun,
            ],
            [
                'package_id' => $customer->package_id,
                'jumlah_tagihan' => $customer->package->harga,
                'status' => 'belum_bayar',
                'tanggal_bayar' => null,
            ]
        );

        if ($payment->wasRecentlyCreated) {
            $jumlahDibuat++;
        }
    }

    return redirect()
        ->route('payments.index')
        ->with(
            'success',
            "Generate tagihan {$periode} {$tahun} berhasil. {$jumlahDibuat} tagihan baru dibuat."
        );
}
    /**
     * Menampilkan detail tagihan.
     */
    public function show(Request $request, Payment $payment)
    {
        $payment->load(['customer', 'package']);
        $returnUrl = $this->paymentListUrl($request->query(), $request->query(), $payment->customer_id);

        return view('payments.show', compact('payment', 'returnUrl'));
    }

    /**
     * Form edit tagihan.
     */
    public function edit(Request $request, Payment $payment)
    {
        $customers = Customer::orderBy('nama')->get();
        $packages = Package::orderBy('harga')->get();

        $returnUrl = $this->paymentListUrl($request->query(), $request->query(), $payment->customer_id);

        return view('payments.edit', compact(
            'payment',
            'customers',
            'packages',
            'returnUrl'
        ));
    }

    /**
     * Mengupdate tagihan.
     */
    public function update(Request $request, Payment $payment)
    {
        $returnFilters = Validator::make($request->query(), [
            'filter_active' => ['nullable', 'boolean'],
            'months' => ['nullable', 'array'],
            'months.*' => ['string', Rule::in(['Januari', 'Februari', 'Maret', 'April', 'Mei', 'Juni', 'Juli', 'Agustus', 'September', 'Oktober', 'November', 'Desember'])],
            'search' => ['nullable', 'string', 'max:255'],
            'tahun' => ['nullable', 'integer', 'min:2020', 'max:2100'],
            'periode' => ['nullable', 'string', Rule::in(Payment::MONTHS)],
            'page' => ['nullable', 'integer', 'min:1'],
        ])->validate();
        $returnUrl = $this->paymentListUrl($request->query(), $returnFilters, $payment->customer_id);

if ($request->status === 'lunas') {
    $request->merge([
        'tanggal_bayar' => $request->tanggal_bayar ?? now()->toDateString(),
    ]);
} else {
    $request->merge([
        'tanggal_bayar' => null,
    ]);
}

      $validated = $request->validate([
    'customer_id' => [
        'required',
        'exists:customers,id',
        Rule::unique('payments')
            ->where(function ($query) use ($request) {
                return $query
                    ->where('periode', $request->periode)
                    ->where('tahun', $request->tahun);
            })
            ->ignore($payment->id),
    ],
    'package_id' => ['required', 'exists:packages,id'],
    'periode' => ['required', 'string', 'max:20'],
    'tahun' => ['required', 'integer', 'min:2020', 'max:2100'],
    'jumlah_tagihan' => ['required', 'numeric', 'min:0'],
    'status' => ['required', 'in:belum_bayar,lunas'],
    'tanggal_bayar' => ['nullable', 'date', 'required_if:status,lunas'],
]);

        $payment->update($validated);

        return redirect($returnUrl)
            ->with('success', 'Tagihan berhasil diperbarui.');
    }

    /**
     * Menghapus tagihan.
     */
    public function destroy(Request $request, Payment $payment)
    {
        $filters = Validator::make($request->all(), [
            'filter_active' => ['nullable', 'boolean'],
            'months' => ['nullable', 'array'],
            'months.*' => ['string', Rule::in(['Januari', 'Februari', 'Maret', 'April', 'Mei', 'Juni', 'Juli', 'Agustus', 'September', 'Oktober', 'November', 'Desember'])],
            'search' => ['nullable', 'string', 'max:255'],
            'tahun' => ['nullable', 'integer', 'min:2020', 'max:2100'],
            'periode' => ['nullable', 'string', Rule::in(Payment::MONTHS)],
            'page' => ['nullable', 'integer', 'min:1'],
        ])->validate();
        $payment->delete();

        return redirect($this->paymentListUrl($request->all(), $filters, $payment->customer_id))
            ->with('success', 'Tagihan berhasil dihapus.');
    }

    private function paymentListUrl(array $context, array $filters, int $customerId): string
    {
        if (($context['from_customer'] ?? null) === '1') {
            $page = filter_var($context['history_page'] ?? null, FILTER_VALIDATE_INT, ['options' => ['min_range' => 2]]);

            return route('customers.show', ['customer' => $customerId] + ($page ? ['history_page' => $page] : []))
                .'#riwayat-tagihan';
        }

        return match (true) {
            ($context['from_unpaid'] ?? null) === '1' => route('payments.unpaid', Arr::except($filters, ['from_unpaid', 'from_paid'])),
            ($context['from_paid'] ?? null) === '1' => route('payments.paid', Arr::only($filters, ['search', 'tahun', 'periode', 'page'])),
            default => route('payments.index', Arr::only($filters, ['search', 'tahun', 'periode', 'page'])),
        };
    }
}