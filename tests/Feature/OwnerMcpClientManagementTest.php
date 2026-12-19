<?php

namespace Tests\Feature;

use App\Models\User;
use Illuminate\Foundation\Testing\RefreshDatabase;
use Illuminate\Support\Facades\DB;
use Tests\TestCase;

class OwnerMcpClientManagementTest extends TestCase
{
    use RefreshDatabase;

    public function test_owner_can_create_rotate_and_revoke_a_client(): void
    {
        $this->actingAs(User::factory()->create(['role' => 'owner']))
            ->post(route('owner.mcp-clients.store'), ['name' => 'reporting-agent'])
            ->assertRedirect(route('owner.mcp-clients.index'));
        $firstToken = session('issued_token');
        $client = DB::table('mcp_clients')->where('name', 'reporting-agent')->first();

        $this->assertNotEmpty($firstToken);
        $this->assertSame(hash('sha256', $firstToken), $client->token_hash);
        $this->assertTrue((bool) $client->active);

        $this->post(route('owner.mcp-clients.rotate', $client->id))
            ->assertRedirect(route('owner.mcp-clients.index'));
        $rotatedToken = session('issued_token');
        $client = DB::table('mcp_clients')->find($client->id);
        $this->assertNotSame($firstToken, $rotatedToken);
        $this->assertSame(hash('sha256', $rotatedToken), $client->token_hash);

        $this->delete(route('owner.mcp-clients.revoke', $client->id))
            ->assertRedirect(route('owner.mcp-clients.index'));
        $this->assertFalse((bool) DB::table('mcp_clients')->find($client->id)->active);
    }

    public function test_admin_cannot_manage_mcp_clients(): void
    {
        $this->actingAs(User::factory()->create(['role' => 'admin']))
            ->get(route('owner.mcp-clients.index'))
            ->assertForbidden();
    }

    public function test_client_list_never_renders_stored_token_hash(): void
    {
        $this->actingAs(User::factory()->create(['role' => 'owner']));
        DB::table('mcp_clients')->insert([
            'name' => 'safe-client', 'token_hash' => hash('sha256', 'secret-token'),
            'active' => true, 'created_at' => now(), 'updated_at' => now(),
        ]);

        $this->get(route('owner.mcp-clients.index'))
            ->assertOk()
            ->assertSee('safe-client')
            ->assertDontSee(hash('sha256', 'secret-token'));
    }
}
