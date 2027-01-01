@props(['years', 'year' => null, 'month' => null, 'withMonth' => true])

<div {{ $attributes->class(['row g-3']) }}>
    <div class="col-6 col-md-4">
        <label for="filterTahun" class="form-label fw-semibold">Tahun</label>
        <select id="filterTahun" name="tahun" class="form-select" onchange="this.form.submit()">
            <option value="">Semua tahun</option>
            @foreach($years as $item)
                <option value="{{ $item }}" @selected((int) $year === $item)>{{ $item }}</option>
            @endforeach
        </select>
    </div>
    @if($withMonth)
        <div class="col-6 col-md-4">
            <label for="filterPeriode" class="form-label fw-semibold">Bulan</label>
            <select id="filterPeriode" name="periode" class="form-select" onchange="this.form.submit()">
                <option value="">Semua bulan</option>
                @foreach(\App\Models\Payment::MONTHS as $item)
                    <option value="{{ $item }}" @selected($month === $item)>{{ $item }}</option>
                @endforeach
            </select>
        </div>
    @endif
    {{ $slot }}
</div>
