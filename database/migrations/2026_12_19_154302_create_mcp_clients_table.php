<?php

use Illuminate\Database\Migrations\Migration;
use Illuminate\Database\Schema\Blueprint;
use Illuminate\Support\Facades\Schema;

return new class extends Migration
{
    /**
     * Run the migrations.
     */
    public function up(): void
    {
        Schema::create('mcp_clients', function (Blueprint $table) {
            $table->id();
            $table->string('name')->unique();
            $table->char('token_hash', 64)->unique();
            $table->boolean('active')->default(true);
            $table->text('allowed_ips')->nullable();
            $table->timestamp('expires_at');
            $table->timestamps();
        });
    }

    /**
     * Reverse the migrations.
     */
    public function down(): void
    {
        Schema::dropIfExists('mcp_clients');
    }
};
