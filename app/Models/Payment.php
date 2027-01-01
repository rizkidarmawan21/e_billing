<?php

namespace App\Models;

use Illuminate\Database\Eloquent\Factories\HasFactory;
use Illuminate\Database\Eloquent\Model;
use Illuminate\Support\Collection;

class Payment extends Model
{
    use HasFactory;

    public const MONTHS = [
        1 => 'Januari', 'Februari', 'Maret', 'April', 'Mei', 'Juni',
        'Juli', 'Agustus', 'September', 'Oktober', 'November', 'Desember',
    ];

    protected $fillable = [
        'customer_id',
        'package_id',
        'periode',
        'tahun',
        'jumlah_tagihan',
        'status',
        'tanggal_bayar',
    ];

    protected $casts = [
        'tanggal_bayar' => 'date',
        'jumlah_tagihan' => 'decimal:2',
    ];

    /**
     * Tahun yang bisa dipilih di filter: semua tahun yang punya tagihan
     * ditambah tahun berjalan, terbaru lebih dulu.
     *
     * @return Collection<int, int>
     */
    public static function billingYears(): Collection
    {
        return static::query()->distinct()->pluck('tahun')
            ->push(now()->year)
            ->map(fn ($year) => (int) $year)
            ->unique()->sortDesc()->values();
    }

    public function customer()
    {
        return $this->belongsTo(Customer::class);
    }

    public function package()
    {
        return $this->belongsTo(Package::class);
    }
}