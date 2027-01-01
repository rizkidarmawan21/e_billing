<?php

use App\Http\Controllers\ProfileController;
use App\Http\Controllers\CustomerController;
use Illuminate\Support\Facades\Route;
use App\Http\Controllers\PackageController;
use App\Http\Controllers\DashboardController;
use App\Http\Controllers\PaymentController;
use App\Http\Controllers\PaymentExportController;
use App\Http\Controllers\UnpaidBillsController;
use App\Http\Controllers\OwnerController;
use App\Http\Controllers\OwnerAdminController;
use App\Http\Controllers\OwnerMcpClientController;
use Illuminate\Support\Facades\DB;

/*
|--------------------------------------------------------------------------
| Web Routes
|--------------------------------------------------------------------------
|
| Here is where you can register web routes for your application. These
| routes are loaded by the RouteServiceProvider and all of them will
| be assigned to the "web" middleware group. Make something great!
|
*/

// Health check ringan: hanya status service + komponen yang mati.
// Tidak membocorkan versi, jumlah tabel, atau jumlah user.
Route::get('/up', function () {
    $down = [];

    try {
        DB::connection()->getPdo();
    } catch (\Throwable $e) {
        $down[] = 'database';
    }

    if ($down === []) {
        return response()->json(['status' => 'ok'], 200);
    }

    return response()->json([
        'status' => 'down',
        'down' => $down,
    ], 503);
})->name('health');

Route::get('/', function () {
    return redirect('/login');
});

Route::get('/dashboard', [DashboardController::class, 'index'])
    ->middleware(['auth', 'verified'])
    ->name('dashboard');

Route::get('/owner/dashboard', [OwnerController::class, 'index'])
    ->middleware(['auth', 'verified', 'role:owner'])
    ->name('owner.dashboard');

Route::get('/owner/laporan', [OwnerController::class, 'laporan'])
    ->middleware(['auth', 'verified', 'role:owner'])
    ->name('owner.laporan');

    Route::get('/owner/monitoring', function () {
    return view('owner.monitoring');
})
    ->middleware(['auth', 'verified', 'role:owner'])
    ->name('owner.monitoring');

    Route::get('/owner/admin', [OwnerAdminController::class, 'index'])
    ->middleware(['auth', 'verified', 'role:owner'])
    ->name('owner.admin.index');

    Route::get('/owner/admin/create', [OwnerAdminController::class, 'create'])
    ->middleware(['auth', 'verified', 'role:owner'])
    ->name('owner.admin.create');
    
    Route::post('/owner/admin', [OwnerAdminController::class, 'store'])
    ->middleware(['auth', 'verified', 'role:owner'])
    ->name('owner.admin.store');

    Route::get('/owner/admin/{user}/edit', [OwnerAdminController::class, 'edit'])
    ->middleware(['auth', 'verified', 'role:owner'])
    ->name('owner.admin.edit');

Route::put('/owner/admin/{user}', [OwnerAdminController::class, 'update'])
    ->middleware(['auth', 'verified', 'role:owner'])
    ->name('owner.admin.update');

Route::delete('/owner/admin/{user}', [OwnerAdminController::class, 'destroy'])
    ->middleware(['auth', 'verified', 'role:owner'])
    ->name('owner.admin.destroy');

Route::prefix('owner/mcp-clients')->name('owner.mcp-clients.')->middleware(['auth', 'verified', 'role:owner'])->group(function () {
    Route::get('/', [OwnerMcpClientController::class, 'index'])->name('index');
    Route::post('/', [OwnerMcpClientController::class, 'store'])->name('store');
    Route::patch('/{client}', [OwnerMcpClientController::class, 'update'])->whereNumber('client')->name('update');
    Route::post('/{client}/rotate', [OwnerMcpClientController::class, 'rotate'])->whereNumber('client')->name('rotate');
    Route::delete('/{client}', [OwnerMcpClientController::class, 'destroy'])->whereNumber('client')->name('destroy');
});

Route::middleware('auth')->group(function () {
    Route::get('/payments/unpaid', [UnpaidBillsController::class, 'index'])->middleware('role:owner,admin')->name('payments.unpaid');
    Route::get('/payments/paid', [PaymentController::class, 'paid'])->middleware('role:owner,admin')->name('payments.paid');
    Route::get('/payments/export', PaymentExportController::class)->middleware('role:owner,admin')->name('payments.export');
    Route::get('/profile', [ProfileController::class, 'edit'])->name('profile.edit');
    Route::patch('/profile', [ProfileController::class, 'update'])->name('profile.update');
    Route::delete('/profile', [ProfileController::class, 'destroy'])->name('profile.destroy');

    Route::resource('customers', CustomerController::class)->middlewareFor('show', 'role:owner,admin');

    Route::resource('packages', PackageController::class);

    Route::post('/payments/generate-monthly', [PaymentController::class, 'generateMonthly'])
    ->name('payments.generate-monthly');
    
    Route::resource('payments', PaymentController::class)->middleware('role:owner,admin');
});

require __DIR__.'/auth.php';
